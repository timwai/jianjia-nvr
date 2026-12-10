package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
)

func testServer(t *testing.T) *Server {
	t.Helper()
	base := t.TempDir()
	s, e := NewServer(Config{DataDir: filepath.Join(base, "runtime"), LibraryRoots: []string{base}, Credentials: map[string]Credential{"test": {AccessKey: "test-only-access", SecretKey: "test-only-secret"}}}, []Channel{{ID: "cam-1", DeviceID: "cam", Name: "门口", Stream: "test", Alternatives: []string{"test"}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
func addLocal(t *testing.T, s *Server, id string) Library {
	t.Helper()
	dir := filepath.Join(s.cfg.LibraryRoots[0], id)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	l := Library{ID: id, Name: id, Type: "local", Path: dir, Writable: true, QuotaBytes: 100 << 20}
	if e := s.validateLibrary(&l); e != nil {
		t.Fatal(e)
	}
	if e := s.store.put("libraries", id, l); e != nil {
		t.Fatal(e)
	}
	return l
}
func fixture(t *testing.T, s *Server) (Segment, Location) {
	t.Helper()
	name := filepath.Join(s.cfg.DataDir, "sample.mkv")
	if e := os.WriteFile(name, []byte("recording fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	l, e := s.library("local")
	if e != nil {
		t.Fatal(e)
	}
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	seg := Segment{ID: "segment-1", ChannelID: "cam-1", Start: start, End: start.Add(time.Minute), Codec: "hevc", Width: 1920, Height: 1080}
	loc, e := s.saveCopy(context.Background(), seg, l, "recordings/cam-1/segment-1.mkv", name)
	if e != nil {
		t.Fatal(e)
	}
	return seg, loc
}
func TestLibraryConfinementAndIdentity(t *testing.T) {
	s := testServer(t)
	l, _ := s.library("local")
	for _, key := range []string{"../escape", "/etc/passwd", "a/../../b", "a\\b", "a/./b", "a//b", "."} {
		if safeKey(key) {
			t.Errorf("accepted unsafe key %q", key)
		}
	}
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(l.Path, "escape")); e != nil {
		t.Fatal(e)
	}
	if e := s.writeObject(context.Background(), l, "escape/file", strings.NewReader("x"), 1, ""); e == nil {
		t.Fatal("symlink escaped library root")
	}
	l.Path = outside
	if _, e := s.localRoot(l); e == nil {
		t.Fatal("accepted outside root")
	}
	l, _ = s.library("local")
	if e := os.Remove(filepath.Join(l.Path, ".jianjia-library.json")); e != nil {
		t.Fatal(e)
	}
	if _, e := s.localRoot(l); e == nil {
		t.Fatal("accepted missing mount identity")
	}
}
func TestIndexDedupAndRebuild(t *testing.T) {
	s := testServer(t)
	seg, loc := fixture(t, s)
	target := addLocal(t, s, "backup")
	name, e := s.materialize(context.Background(), loc)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.saveCopy(context.Background(), seg, target, loc.Key, name); e != nil {
		t.Fatal(e)
	}
	rows, e := s.store.segments("cam-1", "", time.Time{}, time.Time{})
	if e != nil || len(rows) != 1 || len(rows[0].Locations) != 2 {
		t.Fatalf("copies not merged: %+v %v", rows, e)
	}
	if _, e = s.store.db.Exec("DELETE FROM locations"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.store.db.Exec("DELETE FROM segments"); e != nil {
		t.Fatal(e)
	}
	if e = s.reindex(context.Background(), target); e != nil {
		t.Fatal(e)
	}
	if e = s.reindex(context.Background(), target); e != nil {
		t.Fatal(e)
	}
	rows, e = s.store.segments("cam-1", "", time.Time{}, time.Time{})
	if e != nil || len(rows) != 1 || len(rows[0].Locations) != 1 {
		t.Fatalf("reindex not idempotent: %+v %v", rows, e)
	}
	if e = os.WriteFile(filepath.Join(target.Path, loc.Key), []byte("corruption"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = s.reindex(context.Background(), target); e == nil {
		t.Fatal("reindexed corrupt recording")
	}
}
func TestIndexFractionalBoundaries(t *testing.T) {
	s := testServer(t)
	seg, loc := fixture(t, s)
	seg.ID = "fraction"
	seg.Start = seg.Start.Add(100 * time.Millisecond)
	seg.End = seg.Start.Add(time.Second)
	loc.ID = "fraction"
	loc.SegmentID = seg.ID
	loc.Key = "fraction.mkv"
	if e := s.store.saveSegment(seg, loc); e != nil {
		t.Fatal(e)
	}
	rows, e := s.store.segments("cam-1", "", seg.Start.Add(-50*time.Millisecond), seg.Start.Add(1*time.Millisecond))
	if e != nil || len(rows) != 2 {
		t.Fatalf("bad fractional overlap: %d %v", len(rows), e)
	}
}
func TestSnapshotPreviewApplyRollbackAndSecretExclusion(t *testing.T) {
	s := testServer(t)
	fixture(t, s)
	if e := s.store.put("policies", "cam-1", Policy{ID: "cam-1", LibraryID: "local", Stream: "test", Enabled: true}); e != nil {
		t.Fatal(e)
	}
	j := Job{ID: uid(), Kind: "snapshot"}
	if e := s.createSnapshot(context.Background(), &j); e != nil {
		t.Fatal(e)
	}
	zr, e := zip.OpenReader(j.Artifact)
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range zr.File {
		r, e := entry.Open()
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(r)
		r.Close()
		if e != nil {
			t.Fatal(e)
		}
		if bytes.Contains(b, []byte("test-only-secret")) || bytes.Contains(b, []byte("test-only-access")) {
			t.Fatal("backup leaked credential")
		}
	}
	zr.Close()
	f, e := os.Open(j.Artifact)
	if e != nil {
		t.Fatal(e)
	}
	preview, e := s.stageRecovery(f)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	if preview.Segments != 1 {
		t.Fatal(preview)
	}
	rollback, e := s.applyRecovery(preview.ID)
	if e != nil {
		t.Fatal(e)
	}
	var p Policy
	if s.store.get("policies", "cam-1", &p) != nil || p.Enabled {
		t.Fatal("restored recording auto-started")
	}
	lib, e := s.library("local")
	if e != nil || lib.Writable || lib.State != "unchecked" {
		t.Fatal("restore enabled storage mutation", lib, e)
	}
	if _, e = s.applyRecovery(rollback); e != nil {
		t.Fatal(e)
	}
}
func TestAlertsAckQuietAndRecovery(t *testing.T) {
	s := testServer(t)
	v := s.settings()
	v.Timezone = "Asia/Shanghai"
	v.QuietStart = "22:00"
	v.QuietEnd = "07:00"
	if !quietAt(v, time.Date(2026, 1, 1, 15, 0, 0, 0, time.UTC)) || quietAt(v, time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC)) {
		t.Fatal("overnight quiet window failed")
	}
	for range 4 {
		s.raise("stream", "cam-1", "断流", "critical")
	}
	alerts, _ := readAll[Alert](s.store, "alerts")
	notes, _ := readAll[Notification](s.store, "notifications")
	if len(alerts) != 1 || alerts[0].Count != 4 || len(notes) != 1 {
		t.Fatalf("alert not deduplicated: %v %v", alerts, notes)
	}
	a := alerts[0]
	a.Acknowledged = true
	_ = s.store.put("alerts", a.ID, a)
	if a.State != "active" {
		t.Fatal("ack recovered alert")
	}
	s.resolve("stream", "cam-1")
	alerts, _ = readAll[Alert](s.store, "alerts")
	notes, _ = readAll[Notification](s.store, "notifications")
	if alerts[0].State != "recovered" || !alerts[0].Acknowledged || len(notes) != 2 {
		t.Fatal("recovery/ack state failed")
	}
}
func TestAPIRejectsCrossOriginAndPrivateJobs(t *testing.T) {
	s := testServer(t)
	for _, tc := range []struct {
		origin, path, body string
		status             int
	}{
		{"https://other.example", "jobs", `{"kind":"snapshot"}`, 403},
		{"", "jobs", `{"kind":"ingest","source":"/etc/passwd"}`, 400},
		{"", "jobs", `{"kind":"export","channel_id":"cam-1"}`, 400},
	} {
		r := httptest.NewRequest("POST", "http://localhost/api/platform/"+tc.path, strings.NewReader(tc.body))
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		s.serve(w, r)
		if w.Code != tc.status {
			t.Fatalf("got %d want %d: %s", w.Code, tc.status, w.Body.String())
		}
	}
	r := httptest.NewRequest("GET", "http://localhost/api/platform/state", nil)
	w := httptest.NewRecorder()
	s.serve(w, r)
	if strings.Contains(w.Body.String(), "test-only-secret") {
		t.Fatal("state leaked credential")
	}
}
func TestRealFFmpegReplayAndExport(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("FFmpeg not installed")
	}
	s := testServer(t)
	name := filepath.Join(s.cfg.DataDir, "synthetic.mkv")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if e := exec.CommandContext(ctx, s.cfg.FFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=10", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "3", "-c:v", "libx265", "-x265-params", "log-level=error", "-c:a", "libopus", name).Run(); e != nil {
		t.Fatal(e)
	}
	info, e := s.probe(ctx, name)
	if e != nil {
		t.Fatal(e)
	}
	if info.Streams[0].CodecName != "hevc" {
		t.Fatal(info)
	}
	l, _ := s.library("local")
	start := time.Now().UTC()
	seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(3 * time.Second), Codec: "hevc", Width: 320, Height: 180}
	loc, e := s.saveCopy(ctx, seg, l, "recordings/cam-1/test.mkv", name)
	if e != nil {
		t.Fatal(e)
	}
	s.sampleDecode(ctx, seg, loc, name)
	if s.healthList()[0].DecodeResult != "passed" {
		t.Fatal(s.healthList())
	}
	j := Job{ID: uid(), Kind: "replay", Source: loc.ID}
	if e = s.makeClip(ctx, &j); e != nil {
		t.Fatal(e)
	}
	info, e = s.probe(ctx, j.Artifact)
	if e != nil || info.Streams[0].CodecName != "h264" {
		t.Fatalf("browser codec: %v %v", info, e)
	}
	j = Job{ID: uid(), Kind: "export", ChannelID: "cam-1", Start: start.Add(time.Second), End: start.Add(2 * time.Second)}
	if e = s.makeClip(ctx, &j); e != nil {
		t.Fatal(e)
	}
	info, e = s.probe(ctx, j.Artifact)
	if e != nil {
		t.Fatal(e)
	}
	if info.Format.Duration < "0.9" || info.Format.Duration > "1.2" {
		t.Fatal("unexpected cut duration", info.Format.Duration)
	}
}
func TestS3RoundTripAndReindex(t *testing.T) {
	endpoint := os.Getenv("JIANJIA_TEST_S3")
	if endpoint == "" {
		t.Skip("set JIANJIA_TEST_S3 for a local S3 integration test")
	}
	s := testServer(t)
	l := Library{ID: "s3test", Name: "对象存储测试", Type: "s3", Endpoint: endpoint, Bucket: "jianjia-test-" + uid(), Region: "us-east-1", Prefix: "camera", CredentialRef: "test", PathStyle: true, Writable: true}
	if e := s.validateLibrary(&l); e != nil {
		t.Fatal(e)
	}
	_ = s.store.put("libraries", l.ID, l)
	client, e := s.s3(l)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if e = client.MakeBucket(ctx, l.Bucket, minio.MakeBucketOptions{Region: l.Region}); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		clean, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for object := range client.ListObjects(clean, l.Bucket, minio.ListObjectsOptions{Recursive: true}) {
			if object.Err == nil {
				_ = client.RemoveObject(clean, l.Bucket, object.Key, minio.RemoveObjectOptions{})
			}
		}
		_ = client.RemoveBucket(clean, l.Bucket)
	})
	if e = s.checkLibrary(ctx, l); e != nil {
		writeErr := s.writeObject(ctx, l, "debug-check", strings.NewReader("test"), 4, "")
		t.Fatalf("%v: %v", e, writeErr)
	}
	seg, loc := fixture(t, s)
	name, e := s.materialize(ctx, loc)
	if e != nil {
		t.Fatal(e)
	}
	copied, e := s.saveCopy(ctx, seg, l, loc.Key, name)
	if e != nil {
		t.Fatal(e)
	}
	assertReplayRange(t, s, l, copied)
	cached, e := s.materialize(ctx, copied)
	if e != nil {
		t.Fatal(e)
	}
	if _, sha, e := hashFile(cached); e != nil || sha != loc.SHA256 {
		t.Fatal("bad cached object")
	}
	if e = s.reindex(ctx, l); e != nil {
		t.Fatal(e)
	}
	rows, e := s.store.segments("cam-1", "", time.Time{}, time.Time{})
	if e != nil || len(rows) != 1 || len(rows[0].Locations) != 2 {
		t.Fatal("S3 copies not merged", e)
	}
	body := `{"ids":["` + copied.ID + `"]}`
	w := managementRequest(s, "DELETE", "libraries/"+l.ID+"/files", body)
	if w.Code != 200 {
		t.Fatal("S3 bulk deletion failed", w.Code, w.Body.String())
	}
	if _, _, e = s.store.location(copied.ID); e == nil {
		t.Fatal("deleted S3 copy remained indexed")
	}
	if _, _, e = s.store.location(loc.ID); e != nil {
		t.Fatal("S3 deletion removed local copy", e)
	}
	if e = s.reindex(ctx, l); e != nil {
		t.Fatal("S3 reindex after delete failed", e)
	}
	if _, _, e = s.store.location(copied.ID); e == nil {
		t.Fatal("deleted S3 manifest resurrected copy")
	}
}

func TestPlatformPWAAssets(t *testing.T) {
	handler := platformUIHandler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/platform/manifest.webmanifest", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("manifest status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Fatalf("manifest content-type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("manifest cache-control = %q", cc)
	}
	var manifest struct {
		Display string `json:"display"`
		Icons   []struct {
			Src string `json:"src"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("invalid manifest json: %v", err)
	}
	if manifest.Display != "standalone" {
		t.Fatalf("manifest display = %q", manifest.Display)
	}
	if len(manifest.Icons) < 2 {
		t.Fatalf("expected manifest icons, got %d", len(manifest.Icons))
	}
	for _, icon := range manifest.Icons {
		iconPath := "/platform/" + strings.TrimPrefix(icon.Src, "./")
		ir := httptest.NewRecorder()
		handler.ServeHTTP(ir, httptest.NewRequest("GET", iconPath, nil))
		if ir.Code != 200 || ir.Body.Len() == 0 {
			t.Fatalf("icon %s unavailable: status=%d bytes=%d", iconPath, ir.Code, ir.Body.Len())
		}
	}

	swRec := httptest.NewRecorder()
	handler.ServeHTTP(swRec, httptest.NewRequest("GET", "/platform/sw.js", nil))
	if swRec.Code != 200 {
		t.Fatalf("sw.js status = %d", swRec.Code)
	}
	if cc := swRec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("sw.js cache-control = %q", cc)
	}
	if !strings.Contains(swRec.Body.String(), `path.includes("/api/")`) {
		t.Fatal("sw.js must bypass /api/ requests")
	}
	files := regexp.MustCompile(`const FILES = (\[[^\n]+\]);`).FindStringSubmatch(swRec.Body.String())
	var precache []string
	if len(files) != 2 || json.Unmarshal([]byte(files[1]), &precache) != nil {
		t.Fatal("sw.js must contain the built precache manifest")
	}
	var hasEntry, hasCSS bool
	for _, name := range precache {
		hasEntry = hasEntry || strings.HasPrefix(name, "assets/index-") && strings.HasSuffix(name, ".js")
		hasCSS = hasCSS || strings.HasSuffix(name, ".css")
		// FileServer redirects /index.html; the worker caches the canonical root.
		if name == "index.html" {
			name = ""
		}
		for _, prefix := range []string{"/platform/", "/nvr/platform/"} {
			asset := httptest.NewRecorder()
			handler.ServeHTTP(asset, httptest.NewRequest("GET", prefix+name, nil))
			if asset.Code != 200 || asset.Body.Len() == 0 {
				t.Fatalf("precache asset %s unavailable: status=%d", prefix+name, asset.Code)
			}
		}
	}
	if !hasEntry || !hasCSS {
		t.Fatal("precache must include entry script and stylesheet")
	}

	s := testServer(t)
	if err := s.initAccounts(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/index.html", "/stream.html", "/platform", "/platform/manifest.webmanifest", "/platform/sw.js", "/platform/icons/icon-192.png"} {
		gr := httptest.NewRecorder()
		if !s.accountGuard(gr, httptest.NewRequest("GET", p, nil)) {
			t.Fatalf("accountGuard blocked PWA asset %s: %d", p, gr.Code)
		}
	}
}
