package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func digestOf(raw string) string { h := sha256.Sum256([]byte(raw)); return hex.EncodeToString(h[:]) }
func TestWebDAVDirectRoundTripWithoutMove(t *testing.T) {
	s := testServer(t)
	var moves atomic.Int32
	endpoint, _ := davFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "MOVE" {
			moves.Add(1)
			w.WriteHeader(500)
			return true
		}
		return false
	})
	l := addDAV(t, s, endpoint)
	l.WebDAVWriteMode = "direct"
	_ = s.store.put("libraries", l.ID, l)
	if err := s.checkLibrary(s.ctx, l); err != nil {
		t.Fatal(err)
	}
	seg, local := fixture(t, s)
	file, _ := s.materialize(s.ctx, local)
	loc, err := s.saveCopy(s.ctx, seg, l, "recordings/cam/clip.mkv", file)
	if err != nil {
		t.Fatal(err)
	}
	// A successful retry reuses the verified immutable object.
	if _, err = s.saveCopy(s.ctx, seg, l, loc.Key, file); err != nil {
		t.Fatal(err)
	}
	_, _ = s.store.db.Exec("DELETE FROM locations WHERE id=?", loc.ID)
	if err = s.reindex(s.ctx, l); err != nil {
		t.Fatal(err)
	}
	w := managementRequest(s, "GET", "media/"+loc.ID+"/original", "")
	if w.Code != 200 || w.Body.String() != "recording fixture" {
		t.Fatal(w.Code, w.Body.String())
	}
	if err = s.deleteObject(s.ctx, l, loc.Key); err != nil {
		t.Fatal(err)
	}
	if moves.Load() != 0 {
		t.Fatal("direct mode used MOVE")
	}
	records, _ := readAll[webdavUpload](s.store, "webdav_uploads")
	if len(records) != 0 {
		t.Fatal("upload intent leaked")
	}
}
func TestWebDAVDirectRetryAndOwnership(t *testing.T) {
	s := testServer(t)
	var corrupt, blockDelete, competing atomic.Bool
	corrupt.Store(true)
	blockDelete.Store(true)
	endpoint, root := davFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "GET" && corrupt.Load() {
			_, _ = io.WriteString(w, "bad")
			return true
		}
		if r.Method == "DELETE" && blockDelete.Load() {
			w.WriteHeader(503)
			return true
		}
		if r.Method == "PUT" && competing.Load() {
			w.WriteHeader(412)
			return true
		}
		return false
	})
	l := addDAV(t, s, endpoint)
	l.WebDAVWriteMode = "direct"
	_ = s.store.put("libraries", l.ID, l)
	key := "recordings/cam/retry.mkv"
	raw := "complete recording"
	if err := s.writeObject(s.ctx, l, key, strings.NewReader(raw), int64(len(raw)), digestOf(raw)); err == nil {
		t.Fatal("corrupt readback accepted")
	}
	pending, _ := readAll[webdavUpload](s.store, "webdav_uploads")
	if len(pending) != 1 {
		t.Fatal("failed cleanup lost retry ownership")
	}
	// Reopen SQLite and recreate the client as after a process restart.
	if err := s.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openStore(s.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	s.store = reopened
	s.storageMu.Lock()
	for _, c := range s.webdavClients {
		c.client.transport.CloseIdleConnections()
	}
	s.webdavClients = make(map[string]webdavClientEntry)
	s.storageMu.Unlock()
	corrupt.Store(false)
	blockDelete.Store(false)
	filename := filepath.Join(root, filepath.FromSlash(l.Prefix+"/"+key))
	_ = os.WriteFile(filename, []byte("partial"), 0600)
	if err := s.writeObject(s.ctx, l, key, strings.NewReader(raw), int64(len(raw)), digestOf(raw)); err != nil {
		t.Fatal(err)
	}
	// No intent: a pre-existing different object belongs to someone else.
	if err := s.writeObject(s.ctx, l, key, strings.NewReader("other"), 5, digestOf("other")); err == nil {
		t.Fatal("foreign object overwritten")
	}
	got, _ := os.ReadFile(filename)
	if string(got) != raw {
		t.Fatal("verified content lost")
	}
	competing.Store(true)
	if err := s.writeObject(s.ctx, l, "recordings/cam/competing", strings.NewReader(raw), int64(len(raw)), digestOf(raw)); err == nil {
		t.Fatal("412 accepted")
	}
	pending, _ = readAll[webdavUpload](s.store, "webdav_uploads")
	if len(pending) != 0 {
		t.Fatal("412 left ownership claim")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()
	if err := s.writeObject(ctx, l, "cancelled", strings.NewReader(raw), int64(len(raw)), digestOf(raw)); err == nil {
		t.Fatal("cancelled upload accepted")
	}
}
func TestWebDAVDirectFailedIngestKeepsStaging(t *testing.T) {
	s := testServer(t)
	endpoint, _ := davFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "GET" {
			_, _ = io.WriteString(w, "corrupt")
			return true
		}
		return false
	})
	l := addDAV(t, s, endpoint)
	l.WebDAVWriteMode = "direct"
	_ = s.store.put("libraries", l.ID, l)
	seg, local := fixture(t, s)
	file, _ := s.materialize(s.ctx, local)
	if _, err := s.saveCopy(s.ctx, seg, l, "recordings/cam/failed", file); err == nil {
		t.Fatal("corrupt upload indexed")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("source lost", err)
	}
	if _, _, err := s.store.location(stable(l.ID + ":recordings/cam/failed")); err == nil {
		t.Fatal("failed copy indexed")
	}
	input := libraryInput{Library: l}
	input.WebDAVWriteMode = "unsafe"
	raw, _ := json.Marshal(input)
	if w := managementRequest(s, "PUT", "libraries/"+l.ID, string(raw)); w.Code != 400 {
		t.Fatal("invalid mode accepted", w.Code)
	}
	b, _ := bundleFromStore(s.store)
	for i := range b.Libraries {
		if b.Libraries[i].ID == l.ID {
			b.Libraries[i].WebDAVWriteMode = "unsafe"
		}
	}
	if err := validateBundle(b); err == nil {
		t.Fatal("invalid restore mode accepted")
	}
}
