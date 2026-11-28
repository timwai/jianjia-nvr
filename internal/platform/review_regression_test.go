package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReviewSnapshotRetryReusesCompletedArchive(t *testing.T) {
	s := testServer(t)
	target := addLocal(t, s, "backup")
	target.Writable = false
	_ = s.store.put("libraries", target.ID, target)
	j := Job{ID: uid(), Kind: "snapshot", Target: target.ID}
	if e := s.createSnapshot(context.Background(), &j); e == nil {
		t.Fatal("expected upload failure")
	}
	if j.Artifact == "" {
		t.Fatal("snapshot was not retained")
	}
	target.Writable = true
	_ = s.store.put("libraries", target.ID, target)
	if e := s.createSnapshot(context.Background(), &j); e != nil {
		t.Fatalf("retry could not upload retained snapshot: %v", e)
	}
}
func TestReviewCopyRejectsCorruptLocalSource(t *testing.T) {
	s := testServer(t)
	_, loc := fixture(t, s)
	target := addLocal(t, s, "backup")
	source, e := s.materialize(context.Background(), loc)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(source, []byte("corrupted recording"), 0600); e != nil {
		t.Fatal(e)
	}
	j := Job{ID: uid(), Kind: "copy", Source: "local", Target: target.ID}
	if e = s.executeJob(context.Background(), &j); e == nil {
		t.Fatal("corrupt source was copied as verified footage")
	}
	rows, e := s.store.segments("", target.ID, time.Time{}, time.Time{})
	if e != nil || len(rows) != 0 {
		t.Fatal("corrupt backup indexed", rows, e)
	}
}
func TestReviewExportRejectsMissingBoundaryCoverage(t *testing.T) {
	s := testServer(t)
	seg, _ := fixture(t, s)
	for _, j := range []Job{
		{ID: uid(), Kind: "export", ChannelID: seg.ChannelID, Start: seg.Start.Add(-time.Second), End: seg.End},
		{ID: uid(), Kind: "export", ChannelID: seg.ChannelID, Start: seg.Start, End: seg.End.Add(time.Second)},
	} {
		if e := s.makeClip(context.Background(), &j); e == nil || !strings.Contains(e.Error(), "完整覆盖") {
			t.Fatalf("missing range was not rejected before transcoding: %v", e)
		}
	}
}
func TestReviewQueueSaturationRecoversPendingFile(t *testing.T) {
	s := testServer(t)
	dir := filepath.Join(s.cfg.DataDir, "stage", "cam-1", "queue")
	_ = os.MkdirAll(dir, 0700)
	filename := filepath.Join(dir, "00000000.mkv")
	_ = os.WriteFile(filename, []byte("retained"), 0600)
	p := pendingSegment{Segment: Segment{ID: "pending-full", ChannelID: "cam-1", Start: time.Now(), End: time.Now().Add(time.Minute)}, LibraryID: "local", Key: "recordings/pending.mkv", Filename: filename}
	_ = atomicJSON(filename+".pending.json", p)
	tx, e := s.store.db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 1000; i++ {
		j := Job{ID: uid(), Kind: "snapshot", State: "queued"}
		raw, _ := json.Marshal(j)
		if _, e = tx.Exec("INSERT INTO records(kind,id,data) VALUES('jobs',?,?)", j.ID, raw); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	s.recoverPending()
	_, _ = s.store.db.Exec("DELETE FROM records WHERE kind='jobs'")
	s.retryIngest()
	jobs, e := readAll[Job](s.store, "jobs")
	if e != nil || len(jobs) != 1 || jobs[0].Source != filename+".pending.json" {
		t.Fatalf("pending footage stranded after queue drained: %v %v", jobs, e)
	}
}
func TestReviewHealthPersistsCurrentState(t *testing.T) {
	s := testServer(t)
	_ = s.store.put("policies", "cam-1", Policy{ID: "cam-1", LibraryID: "local", Enabled: true})
	s.setHealth("cam-1", func(h *Health) {
		h.State = "receiving"
		h.SessionStart = time.Now().Add(-time.Minute)
		h.LastMedia = time.Now().Add(-30 * time.Second)
	})
	s.inspectHealth()
	var persisted Health
	if e := s.store.get("health", "cam-1", &persisted); e != nil || persisted.State != "stalled" {
		t.Fatal("persisted stale health state", persisted, e)
	}
}
func TestReviewLibraryProbeCannotUndoConcurrentEdit(t *testing.T) {
	s := testServer(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer remote.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	l := Library{ID: "probe-race", Name: "before", Type: "s3", Endpoint: remote.URL, Bucket: "test-bucket", Region: "us-east-1", CredentialRef: "test", Prefix: "footage", Writable: false}
	if e := s.validateLibrary(&l); e != nil {
		t.Fatal(e)
	}
	_ = s.store.put("libraries", l.ID, l)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := httptest.NewRequest("POST", "http://localhost/api/platform/libraries/"+l.ID+"/check", strings.NewReader("{}"))
		s.serve(httptest.NewRecorder(), r)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not start")
	}
	l.Name = "after"
	raw, _ := json.Marshal(l)
	r := httptest.NewRequest("PUT", "http://localhost/api/platform/libraries/"+l.ID, strings.NewReader(string(raw)))
	w := httptest.NewRecorder()
	s.serve(w, r)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	close(release)
	<-done
	current, e := s.library(l.ID)
	if e != nil || current.Name != "after" {
		t.Fatal("probe overwrote newer configuration", current, e)
	}
}
