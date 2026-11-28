package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestReviewCompletedIngestReleasesCrashLeftovers(t *testing.T) {
	s := testServer(t)
	seg, loc := fixture(t, s)
	source, e := s.materialize(context.Background(), loc)
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(s.cfg.DataDir, "stage", "cam-1", "leftover")
	_ = os.MkdirAll(dir, 0700)
	name := filepath.Join(dir, "00000000.mkv")
	raw, _ := os.ReadFile(source)
	_ = os.WriteFile(name, raw, 0600)
	pending := pendingSegment{Segment: seg, LibraryID: loc.LibraryID, Key: loc.Key, Filename: name}
	_ = atomicJSON(name+".pending.json", pending)
	old := Job{ID: uid(), Kind: "ingest", Target: loc.LibraryID, Source: name + ".pending.json", State: "completed"}
	_ = s.store.put("jobs", old.ID, old)
	s.enqueuePending()
	jobs, _ := readAll[Job](s.store, "jobs")
	var queued *Job
	for i := range jobs {
		if jobs[i].State == "queued" {
			queued = &jobs[i]
		}
	}
	if queued == nil {
		t.Fatal("completed job stranded its leftover staging file")
	}
	_ = os.Remove(name) // Simulate a crash between removing video and removing its manifest.
	if e = s.executeJob(context.Background(), queued); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(name + ".pending.json"); !os.IsNotExist(e) {
		t.Fatal("leftover manifest not released", e)
	}
}
func TestReviewHealthyIngestDoesNotRecoverAnotherFailure(t *testing.T) {
	s := testServer(t)
	seg, loc := fixture(t, s)
	s.raise("upload", "local", "归档失败", "critical")
	_ = s.store.put("jobs", "still-failed", Job{ID: "still-failed", Kind: "ingest", Target: "local", State: "failed"})
	j := Job{ID: uid(), Kind: "ingest", Target: "local"}
	p := pendingSegment{Segment: seg, LibraryID: "local", Key: loc.Key, Filename: filepath.Join(s.cfg.DataDir, "no-source")}
	if e := s.finishIngest(&j, p); e != nil {
		t.Fatal(e)
	}
	var a Alert
	_ = s.store.get("alerts", stable("upload:local"), &a)
	if a.State != "active" {
		t.Fatal("other failed ingest was falsely reported recovered")
	}
}

func TestReviewTranscodingStopsAtCacheBudget(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("FFmpeg not installed")
	}
	s := testServer(t)
	s.cfg.CacheBytes = 1024
	dir := filepath.Join(s.cfg.DataDir, "exports", "budget")
	_ = os.MkdirAll(dir, 0700)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	started := time.Now()
	e := s.runMedia(ctx, "-v", "error", "-nostdin", "-y", "-re", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30", "-t", "6", "-c:v", "mpeg4", "-f", "avi", filepath.Join(dir, "output.avi"))
	if e == nil || !strings.Contains(e.Error(), "配额") || time.Since(started) > 5*time.Second {
		t.Fatal("transcoding escaped cache budget", e, time.Since(started))
	}
}
func TestReviewSourceOptionsUseExactAllowLists(t *testing.T) {
	valid := SourceConfig{Name: "review-source", AccountRef: "123", Region: "cn", Host: "relay", DID: "456", Model: "test.camera"}
	if !validSource(valid) {
		t.Fatal("valid source rejected")
	}
	for _, field := range []string{"region", "quality", "transport"} {
		v := valid
		switch field {
		case "region":
			v.Region = "cn|de"
		case "quality":
			v.Quality = "0|1"
		case "transport":
			v.Transport = "relay|lan"
		}
		if validSource(v) {
			t.Fatal("accepted compound option", field)
		}
	}
}
func TestReviewLibraryProbeReusesTransport(t *testing.T) {
	s := testServer(t)
	l := Library{ID: "pooled", Endpoint: "http://127.0.0.1:19333", Region: "us-east-1", CredentialRef: "test", PathStyle: true}
	first, e := s.s3(l)
	if e != nil {
		t.Fatal(e)
	}
	second, e := s.s3(l)
	if e != nil || first != second {
		t.Fatal("S3 calls keep allocating new transports", e)
	}
	l.Endpoint = "http://127.0.0.1:19334"
	third, e := s.s3(l)
	if e != nil || third == first {
		t.Fatal("changed endpoint reused old client", e)
	}
}

func TestReviewRetentionHonorsLatestReadOnlySetting(t *testing.T) {
	s := testServer(t)
	_, loc := fixture(t, s)
	l, _ := s.library("local")
	l.RetentionDays = 1
	stale := l
	l.Writable = false
	_ = s.store.put("libraries", l.ID, l)
	s.prune(context.Background(), stale)
	if _, _, e := s.store.location(loc.ID); e != nil {
		t.Fatal("stale cleanup deleted a read-only library's recording", e)
	}
}
func TestReviewReadOnlyLibraryStopsRecorder(t *testing.T) {
	s := testServer(t)
	l, _ := s.library("local")
	l.Writable = false
	_ = s.store.put("libraries", l.ID, l)
	_ = s.store.put("policies", "cam-1", Policy{ID: "cam-1", LibraryID: "local", Enabled: true})
	cancelled := false
	s.runs["cam-1"] = func() { cancelled = true }
	s.reconcile()
	if !cancelled {
		t.Fatal("recording continued after the target was made read-only")
	}
	delete(s.runs, "cam-1")
}

func TestReviewRejectsDigestTraversal(t *testing.T) {
	s := testServer(t)
	seg, loc := fixture(t, s)
	loc.SHA256 = strings.Repeat("../", 21) + "x"
	libs, _ := readAll[Library](s.store, "libraries")
	seg.Locations = []Location{loc}
	b := recoveryBundle{Version: 1, Libraries: libs, Channels: s.channels, Settings: s.settings(), Segments: []Segment{seg}}
	if e := validateBundle(b); e == nil {
		t.Fatal("non-hex digest accepted in recovery")
	}
	if _, e := s.materialize(context.Background(), loc); e == nil {
		t.Fatal("non-hex digest accepted as a cache path")
	}
}
func TestReviewRejectsLibraryContainingRuntime(t *testing.T) {
	root := t.TempDir()
	runtime := filepath.Join(root, "shared", "runtime")
	s, e := NewServer(Config{DataDir: runtime, LibraryRoots: []string{root}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	l := Library{ID: "parent", Name: "parent", Type: "local", Path: filepath.Dir(runtime), Writable: true}
	if e = s.validateLibrary(&l); e == nil {
		t.Fatal("runtime files exposed through parent library")
	}
}
func TestReviewRejectsTrailingRecoveryJSON(t *testing.T) {
	s := testServer(t)
	bundle, e := bundleFromStore(s.store)
	if e != nil {
		t.Fatal(e)
	}
	var raw bytes.Buffer
	z := zip.NewWriter(&raw)
	entry, _ := z.Create("recovery.json")
	_ = json.NewEncoder(entry).Encode(bundle)
	_, _ = entry.Write([]byte("trailing data"))
	_ = z.Close()
	if _, e = s.stageRecovery(bytes.NewReader(raw.Bytes())); e == nil {
		t.Fatal("accepted trailing recovery content")
	}
}
func TestReviewFailedClipReleasesWorkDirectory(t *testing.T) {
	s := testServer(t)
	seg, _ := fixture(t, s)
	j := Job{ID: uid(), Kind: "export", ChannelID: seg.ChannelID, Start: seg.Start.Add(time.Second), End: seg.Start.Add(2 * time.Second)}
	if e := s.makeClip(context.Background(), &j); e == nil {
		t.Fatal("fixture is intentionally not decodable media")
	}
	if _, e := os.Stat(filepath.Join(s.cfg.DataDir, "exports", j.ID)); !os.IsNotExist(e) {
		t.Fatal("failed transcoding left work files", e)
	}
}
func TestReviewRestoreRollbackRemovesAddedSources(t *testing.T) {
	streams.HandleFunc("xiaomi", func(string) (core.Producer, error) { return nil, errors.New("test camera must not be dialed") })
	configured := SourceConfig{Name: "review-configured", AccountRef: "123", Region: "cn", Host: "relay", DID: "456", Model: "test.camera", Transport: "relay"}
	added := configured
	added.Name = "review-restored"
	added.DID = "789"
	if _, e := streams.New(configured.Name, sourceURL(configured)); e != nil {
		t.Fatal(e)
	}
	defer streams.Delete(configured.Name)
	defer streams.Delete(added.Name)
	root := t.TempDir()
	s, e := NewServer(Config{DataDir: filepath.Join(root, "runtime"), LibraryRoots: []string{root}}, discoverChannels())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	bundle, e := bundleFromStore(s.store)
	if e != nil {
		t.Fatal(e)
	}
	device := stable(added.AccountRef + ":" + added.DID)
	bundle.Channels = append(bundle.Channels, Channel{ID: device + "-1", DeviceID: device, Name: added.Name, Model: added.Model, Lens: 1, Stream: added.Name, Alternatives: []string{added.Name}, Sources: []SourceConfig{added}})
	id := uid()
	if e = atomicJSON(filepath.Join(s.cfg.DataDir, "recovery", id+".json"), bundle); e != nil {
		t.Fatal(e)
	}
	rollback, e := s.applyRecovery(id)
	if e != nil {
		t.Fatal(e)
	}
	if streams.Get(added.Name) == nil {
		t.Fatal("restored source was not installed")
	}
	if _, e = s.applyRecovery(rollback); e != nil {
		t.Fatal(e)
	}
	if streams.Get(added.Name) != nil {
		t.Fatal("rollback left the restored source installed")
	}
	if streams.Get(configured.Name) == nil {
		t.Fatal("rollback removed a configured source")
	}
	persisted, _ := readAll[Channel](s.store, "restored_channels")
	for _, c := range persisted {
		for _, source := range c.Sources {
			if source.Name == added.Name {
				t.Fatal("removed source would return after restart")
			}
		}
	}
}
func TestReviewExportTrimsOverlappingSegments(t *testing.T) {
	start := time.Now().UTC()
	a := Segment{ID: "a", Start: start, End: start.Add(10 * time.Second)}
	b := Segment{ID: "b", Start: start.Add(8 * time.Second), End: start.Add(20 * time.Second)}
	spans, e := exportSpans([]Segment{a, b}, start, start.Add(20*time.Second))
	if e != nil || len(spans) != 2 || !spans[1].Start.Equal(a.End) {
		t.Fatal("overlapping footage duplicated", spans, e)
	}
}
