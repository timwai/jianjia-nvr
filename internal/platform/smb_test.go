package platform

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
)

func TestSMBValidationAndCredentials(t *testing.T) {
	for _, raw := range []string{"nas", "smb://NAS:445/", "127.0.0.1:19445", "smb://[::1]:445"} {
		if _, err := smbEndpoint(raw); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{"smb://user:pass@nas", "smb://nas/share", "http://nas", "smb://nas?x=1", "smb://nas:0", "smb://nas:65536", "smb://nas#x"} {
		if _, err := smbEndpoint(raw); err == nil {
			t.Fatal("unsafe endpoint", raw)
		}
	}
	for _, key := range []string{"../escape", "a/../../escape", "a\\b", "a:stream", "a/CON.txt", "a/LPT9", "a/b.", "a/b ", "a/*", "a/\n"} {
		if safeSMBKey(key) {
			t.Fatal("unsafe key", key)
		}
	}
	s := testServer(t)
	input := libraryInput{Library: Library{Name: "SMB", Type: "smb", Endpoint: "NAS", Share: "recordings", Prefix: "独立录像", Username: "camera", Writable: true}, Password: "test-only-smb-password"}
	raw, _ := json.Marshal(input)
	w := managementRequest(s, "POST", "libraries", string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var l Library
	_ = json.Unmarshal(w.Body.Bytes(), &l)
	if strings.Contains(w.Body.String(), input.Password) {
		t.Fatal("password leaked")
	}
	if l.Endpoint != "smb://nas:445" {
		t.Fatal(l.Endpoint)
	}
	input.Library = l
	input.Password = ""
	raw, _ = json.Marshal(input)
	w = managementRequest(s, "PUT", "libraries/"+l.ID, string(raw))
	if w.Code != 200 {
		t.Fatal("blank password edit", w.Code, w.Body.String())
	}
	c, err := s.storageCredential(l)
	if err != nil || c.Password != "test-only-smb-password" {
		t.Fatal("secret not preserved", err)
	}
	input.ID = ""
	input.Name = "重叠"
	input.Prefix = "独立录像/子目录"
	input.Password = "test-only-smb-password"
	raw, _ = json.Marshal(input)
	if w = managementRequest(s, "POST", "libraries", string(raw)); w.Code != 400 {
		t.Fatal("overlap accepted", w.Code)
	}
	bundle, err := bundleFromStore(s.store)
	if err != nil {
		t.Fatal(err)
	}
	if err = validateBundle(bundle); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(bundle)
	if strings.Contains(string(encoded), "test-only-smb-password") {
		t.Fatal("secret leaked in recovery")
	}
	if quota, disk := s.libraryNeedsSpace(l, 1, 0); quota || disk {
		t.Fatal("SMB checked host disk")
	}
}
func TestSMBIntegrationRoundTrip(t *testing.T) {
	endpoint := os.Getenv("JIANJIA_TEST_SMB")
	if endpoint == "" {
		t.Skip("set JIANJIA_TEST_SMB for isolated Samba integration")
	}
	s := testServer(t)
	input := libraryInput{Library: Library{Name: "SMB integration", Type: "smb", Endpoint: endpoint, Share: "recordings", Prefix: "test-" + uid(), Username: "jianjia-test", Writable: true}, Password: "test-only-smb-password"}
	raw, _ := json.Marshal(input)
	w := managementRequest(s, "POST", "libraries", string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var l Library
	_ = json.Unmarshal(w.Body.Bytes(), &l)
	if err := s.checkLibrary(s.ctx, l); err != nil {
		t.Fatal(err)
	}
	seg, local := fixture(t, s)
	file, _ := s.materialize(s.ctx, local)
	key := "recordings/庭院 #1/2026-12-10/分片.mkv"
	loc, err := s.saveCopy(s.ctx, seg, l, key, file)
	if err != nil {
		t.Fatal(err)
	}
	assertReplayRange(t, s, l, loc)
	t.Cleanup(func() {
		_ = s.deleteObject(context.Background(), l, key)
		_ = s.deleteObject(context.Background(), l, key+".meta.json")
	})
	f, err := s.readObject(s.ctx, l, key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(data) != "recording fixture" {
		t.Fatal("readback", err)
	}
	// Object APIs must not recursively delete directories or overwrite them.
	for _, dir := range []string{"recordings", "recordings/庭院 #1"} {
		if err = s.deleteObject(s.ctx, l, dir); err == nil {
			t.Fatal("deleted directory")
		}
		if err = s.writeObject(s.ctx, l, dir, strings.NewReader("x"), 1, ""); err == nil {
			t.Fatal("overwrote directory")
		}
	}
	_, _ = s.store.db.Exec("DELETE FROM locations WHERE id=?", loc.ID)
	if err = s.reindex(s.ctx, l); err != nil {
		t.Fatal("reindex", err)
	}
	w = managementRequest(s, "GET", "media/"+loc.ID+"/original", "")
	if w.Code != 200 || w.Body.String() != "recording fixture" {
		t.Fatal("playback", w.Code, w.Body.String())
	}
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()
	if _, err = s.readObject(ctx, l, key); err == nil {
		t.Fatal("cancelled operation accepted")
	}
	readonly := l
	readonly.Writable = false
	if err = s.deleteObject(s.ctx, readonly, key); err == nil {
		t.Fatal("read-only delete accepted")
	}
	input.Library = l
	input.Password = "wrong-test-password"
	raw, _ = json.Marshal(input)
	w = managementRequest(s, "PUT", "libraries/"+l.ID, string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	if err = s.checkLibrary(s.ctx, l); err == nil || strings.Contains(err.Error(), "wrong-test-password") {
		t.Fatal("bad credentials accepted or leaked")
	}
	input.Password = "test-only-smb-password"
	raw, _ = json.Marshal(input)
	w = managementRequest(s, "PUT", "libraries/"+l.ID, string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	body, _ := json.Marshal(map[string]any{"ids": []string{loc.ID}})
	w = managementRequest(s, "DELETE", "libraries/"+l.ID+"/files", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err = s.reindex(s.ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.store.location(loc.ID); err == nil {
		t.Fatal("deleted recording resurrected")
	}
}
