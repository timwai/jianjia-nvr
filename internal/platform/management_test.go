package platform

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func managementRequest(s *Server, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "http://localhost/api/platform/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	s.serve(w, r)
	return w
}

func TestManagementStopQueuedJobCannotStart(t *testing.T) {
	s := testServer(t)
	j, err := s.newJob(Job{Kind: "copy", Target: "local"})
	if err != nil {
		t.Fatal(err)
	}
	w := managementRequest(s, "POST", "jobs/"+j.ID+"/stop", "{}")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	s.runJobs()
	var result Job
	_ = s.store.get("jobs", j.ID, &result)
	if result.State != "cancelled" || result.Attempt != 0 {
		t.Fatal("stopped job was started", result)
	}
	w = managementRequest(s, "DELETE", "jobs/"+j.ID, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if s.store.get("jobs", j.ID, &result) == nil {
		t.Fatal("record not deleted")
	}
}

func TestManagementStopActiveWorkerKeepsCancellation(t *testing.T) {
	s := testServer(t)
	fixture(t, s)
	target := addLocal(t, s, "backup")
	j, err := s.newJob(Job{Kind: "copy", Target: target.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Hold the destination lock so the worker is certainly running when stopped.
	s.mutationMu.Lock()
	s.runJobs()
	s.jobsMu.Lock()
	done := s.jobDone[j.ID]
	s.jobsMu.Unlock()
	w := managementRequest(s, "POST", "jobs/"+j.ID+"/stop", "{}")
	if w.Code != 200 {
		s.mutationMu.Unlock()
		t.Fatal(w.Code, w.Body.String())
	}
	w = managementRequest(s, "DELETE", "jobs/"+j.ID, "")
	if w.Code != 409 && w.Code != 200 {
		s.mutationMu.Unlock()
		t.Fatal("unexpected deletion response", w.Code)
	}
	deleted := w.Code == 200
	s.mutationMu.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not exit after stop")
	}
	var result Job
	err = s.store.get("jobs", j.ID, &result)
	if deleted && err == nil {
		t.Fatal("finished worker resurrected deleted record")
	}
	if !deleted && result.State != "cancelled" {
		t.Fatal("worker overwrote stop state", result.State)
	}
	if _, _, err = s.store.location(stable("local:recordings/cam-1/segment-1.mkv")); err != nil {
		t.Fatal("source recording was lost", err)
	}
}

func TestManagementHistoryFiltersProtectPendingIngest(t *testing.T) {
	s := testServer(t)
	for _, j := range []Job{{ID: "done-copy", Kind: "copy", State: "completed"}, {ID: "failed-export", Kind: "export", State: "failed"}, {ID: "pending", Kind: "copy", State: "queued"}, {ID: "pending-ingest", Kind: "ingest", State: "failed"}} {
		if err := s.store.put("jobs", j.ID, j); err != nil {
			t.Fatal(err)
		}
	}
	w := managementRequest(s, "DELETE", "jobs?kind=copy", "")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var j Job
	if s.store.get("jobs", "done-copy", &j) == nil {
		t.Fatal("completed copy remained")
	}
	for _, id := range []string{"failed-export", "pending", "pending-ingest"} {
		if s.store.get("jobs", id, &j) != nil {
			t.Fatal("wrong record cleared", id)
		}
	}
	w = managementRequest(s, "POST", "jobs/pending-ingest/stop", "{}")
	if w.Code != 409 {
		t.Fatal("allowed cancelling unique pending ingest", w.Code)
	}
	w = managementRequest(s, "DELETE", "jobs/pending-ingest", "")
	if w.Code != 409 {
		t.Fatal("lost pending ingest record", w.Code)
	}
}

func TestManagementCacheProtectsReadersAndUniqueStage(t *testing.T) {
	s := testServer(t)
	for _, name := range []string{"cache/remote.mkv", "exports/orphan/result.mp4", "recovery/test.zip", "stage/cam/unique.mkv"} {
		p := filepath.Join(s.cfg.DataDir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0700)
		_ = os.WriteFile(p, []byte("test"), 0600)
	}
	s.artifactMu.RLock()
	w := managementRequest(s, "DELETE", "cache/all", "")
	s.artifactMu.RUnlock()
	if w.Code != 409 {
		t.Fatal("cache removed while being read", w.Code)
	}
	w = managementRequest(s, "DELETE", "cache/all", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, name := range []string{"cache/remote.mkv", "exports/orphan/result.mp4", "recovery/test.zip"} {
		if _, err := os.Stat(filepath.Join(s.cfg.DataDir, name)); !os.IsNotExist(err) {
			t.Fatal("orphan cache retained", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "stage/cam/unique.mkv")); err != nil {
		t.Fatal("unique staged video deleted")
	}
}

func TestManagementLibraryDeleteKeepsOtherCopyAndRejectsMixedBatch(t *testing.T) {
	s := testServer(t)
	seg, local := fixture(t, s)
	backup := addLocal(t, s, "backup")
	file, err := s.materialize(context.Background(), local)
	if err != nil {
		t.Fatal(err)
	}
	copy, err := s.saveCopy(context.Background(), seg, backup, local.Key, file)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"ids": []string{local.ID, copy.ID}})
	w := managementRequest(s, "DELETE", "libraries/local/files", string(body))
	if w.Code != 400 {
		t.Fatal("cross-library batch accepted", w.Code)
	}
	if _, err = os.Stat(file); err != nil {
		t.Fatal("partially deleted invalid batch", err)
	}
	w = managementRequest(s, "GET", "libraries/local/files?from=2026-01-02T03:00:00Z&to=2026-01-02T04:00:00Z", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"copies":2`) {
		t.Fatal(w.Code, w.Body.String())
	}
	body, _ = json.Marshal(map[string]any{"ids": []string{local.ID, local.ID}})
	w = managementRequest(s, "DELETE", "libraries/local/files", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, _, err = s.store.location(local.ID); err == nil {
		t.Fatal("deleted location stayed indexed")
	}
	if _, _, err = s.store.location(copy.ID); err != nil {
		t.Fatal("other copy lost", err)
	}
	if _, err = s.materialize(context.Background(), copy); err != nil {
		t.Fatal("remaining copy unreadable", err)
	}
	if err = s.reindex(context.Background(), s.mustLibrary(t, "local")); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.store.location(local.ID); err == nil {
		t.Fatal("deleted manifest resurrected file")
	}
}

func (s *Server) mustLibrary(t *testing.T, id string) Library {
	t.Helper()
	l, err := s.library(id)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestManagementLibraryReadOnlyAndJobProtection(t *testing.T) {
	s := testServer(t)
	_, loc := fixture(t, s)
	body, _ := json.Marshal(map[string]any{"ids": []string{loc.ID}})
	_ = s.store.put("jobs", "using", Job{ID: "using", Kind: "export", State: "queued"})
	w := managementRequest(s, "DELETE", "libraries/local/files", string(body))
	if w.Code != 409 {
		t.Fatal("deleted file needed by queued export", w.Code)
	}
	_, _ = s.store.db.Exec("DELETE FROM records WHERE kind='jobs'")
	l := s.mustLibrary(t, "local")
	l.Writable = false
	_ = s.store.put("libraries", l.ID, l)
	w = managementRequest(s, "DELETE", "libraries/local/files", string(body))
	if w.Code != 409 {
		t.Fatal("read-only file deleted", w.Code)
	}
}

func TestManagementDeviceRenameAndRemovalSurviveRebuild(t *testing.T) {
	s := testServer(t)
	_ = s.store.put("policies", "cam-1", Policy{ID: "cam-1", Enabled: true, LibraryID: "local", Stream: "test"})
	w := managementRequest(s, "PUT", "devices/cam", `{"name":"客厅"}`)
	if w.Code != 200 || s.channels[0].Name != "客厅" {
		t.Fatal(w.Code, w.Body.String(), s.channels)
	}
	w = managementRequest(s, "DELETE", "devices/cam", "")
	if w.Code != 200 || len(s.channels) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	var p Policy
	_ = s.store.get("policies", "cam-1", &p)
	if p.Enabled {
		t.Fatal("removed device still recording")
	}
	s.channels = []Channel{{ID: "cam-1", DeviceID: "cam", Name: "original"}}
	s.applyDeviceOverrides()
	if len(s.channels) != 0 {
		t.Fatal("removed device reappeared")
	}
}

func TestManagementDeviceOverridesRecovery(t *testing.T) {
	s := testServer(t)
	longName := strings.Repeat("名", 80)
	body, _ := json.Marshal(map[string]string{"name": longName})
	w := managementRequest(s, "PUT", "devices/cam", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	named, err := bundleFromStore(s.store)
	if err != nil {
		t.Fatal(err)
	}
	if err = validateBundle(named); err != nil {
		t.Fatal("valid Unicode device name could not be backed up", err)
	}
	original := deviceOverride{ID: "cam", Name: "恢复名称", Removed: true}
	previousRevision := s.configRevision()
	_ = s.store.put("device_overrides", original.ID, original)
	if s.configRevision() == previousRevision {
		t.Fatal("device settings changes were not included in recovery preview revision")
	}
	bundle, err := bundleFromStore(s.store)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.DeviceOverrides) != 1 || bundle.DeviceOverrides[0] != original {
		t.Fatal("device state omitted from recovery bundle")
	}
	_ = s.store.put("device_overrides", original.ID, deviceOverride{ID: "cam", Name: "修改后的名称"})
	_ = os.MkdirAll(filepath.Join(s.cfg.DataDir, "recovery"), 0700)
	id := uid()
	if err = atomicJSON(filepath.Join(s.cfg.DataDir, "recovery", id+".json"), bundle); err != nil {
		t.Fatal(err)
	}
	rollback, err := s.applyRecovery(id)
	if err != nil {
		t.Fatal(err)
	}
	var restored deviceOverride
	_ = s.store.get("device_overrides", original.ID, &restored)
	if restored != original {
		t.Fatal("device settings were not restored", restored)
	}
	if _, err = s.applyRecovery(rollback); err != nil {
		t.Fatal(err)
	}
	_ = s.store.get("device_overrides", original.ID, &restored)
	if restored.Name != "修改后的名称" || restored.Removed {
		t.Fatal("device settings were not rolled back", restored)
	}
}

func TestManagementMembersCannotDeleteOrControlPrivacy(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	u := addIdentity(t, s, admin, "member", "member", []string{"cam-1"})
	cookie := loginIdentity(t, s, u.Username)
	for _, v := range [][2]string{{"DELETE", "jobs"}, {"DELETE", "cache/all"}, {"DELETE", "libraries/local/files"}, {"DELETE", "devices/cam"}, {"PUT", "channels/cam-1/privacy"}} {
		w, _ := identityRequest(t, s, cookie, v[0], v[1], map[string]any{})
		if w.Code != 403 {
			t.Fatal("member allowed management operation", v, w.Code)
		}
	}
	w, _ := identityRequest(t, s, cookie, "GET", "channels/cam-1/connection", nil)
	if w.Code != 200 {
		t.Fatal("member cannot resolve own camera", w.Code)
	}
	w, _ = identityRequest(t, s, cookie, "GET", "channels/not-allowed/connection", nil)
	if w.Code != 403 {
		t.Fatal("member accessed unassigned connection", w.Code)
	}
}

func TestAutoConnectionOrderDeduplicatesAliases(t *testing.T) {
	c := Channel{Alternatives: []string{"relay", "lan-alias", "lan"}, Routes: map[string]string{"relay": "relay", "lan-alias": "lan", "lan": "lan"}, Sources: []SourceConfig{{Name: "lan", Host: "192.0.2.1"}, {Name: "lan-alias", Host: "192.0.2.1"}, {Name: "relay", Host: "relay", Transport: "relay"}}}
	routes := connectionOrder(c)
	if len(routes) != 2 || routes[0] != "lan-alias" || routes[1] != "relay" {
		t.Fatal(routes)
	}
	failed := map[string]time.Time{connectionIdentity(c, "lan"): time.Now()}
	if got := nextConnection(c, failed); got != "relay" {
		t.Fatal("did not switch away from failed LAN aliases", got)
	}
	s := testServer(t)
	s.controlMu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, ok := s.channelSnapshot(ctx, "cam-1")
	s.controlMu.Unlock()
	if ok {
		t.Fatal("cancelled recorder waited for recovery lock")
	}
}

func TestAutoRecordingRetriesAlternateConnection(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("shell fixture is Unix only")
	}
	s := testServer(t)
	s.channels[0].Alternatives = []string{"lan", "relay"}
	s.channels[0].Routes = map[string]string{"lan": "lan", "relay": "relay"}
	log := filepath.Join(t.TempDir(), "attempts.log")
	program := filepath.Join(t.TempDir(), "ffmpeg-fixture")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+log+"'\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s.cfg.FFmpeg = program
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	s.supervise(ctx, Policy{ID: "cam-1", Enabled: true, LibraryID: "local", Stream: "auto"})
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 || !strings.Contains(lines[0], "/lan") || !strings.Contains(lines[1], "/relay") {
		t.Fatal("recording did not fail over", lines)
	}
}
