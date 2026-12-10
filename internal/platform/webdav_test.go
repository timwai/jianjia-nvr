package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"golang.org/x/net/webdav"
)

func davFixture(t *testing.T, intercept func(http.ResponseWriter, *http.Request) bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	handler := &webdav.Handler{Prefix: "/dav/user", FileSystem: webdav.Dir(root), LockSystem: webdav.NewMemLS()}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if !ok || username != "dav-user" || password != "test-only-dav-password" {
			w.WriteHeader(401)
			return
		}
		if intercept != nil && intercept(w, r) {
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(remote.Close)
	return remote.URL + "/dav/user", root
}

func addDAV(t *testing.T, s *Server, endpoint string) Library {
	t.Helper()
	input := libraryInput{Library: Library{Name: "WebDAV 测试", Type: "webdav", Endpoint: endpoint, Prefix: "录像/庭院 #1", Username: "dav-user", Writable: true}, Password: "test-only-dav-password"}
	raw, _ := json.Marshal(input)
	w := managementRequest(s, "POST", "libraries", string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var l Library
	if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestWebDAVRoundTripReindexAndFileManagement(t *testing.T) {
	s := testServer(t)
	endpoint, root := davFixture(t, nil)
	l := addDAV(t, s, endpoint)
	ctx := context.Background()
	if err := s.checkLibrary(ctx, l); err != nil {
		t.Fatal(err)
	}
	danger := filepath.Join(root, filepath.FromSlash(l.Prefix), "untouched")
	if err := os.Mkdir(danger, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(danger, "keep.txt"), []byte("unrelated file"), 0600)
	if err := s.deleteObject(ctx, l, "untouched"); err == nil {
		t.Fatal("recursive directory delete allowed")
	}
	if err := s.writeObject(ctx, l, "untouched", strings.NewReader("x"), 1, ""); err == nil {
		t.Fatal("overwriting a directory allowed")
	}
	if _, err := os.Stat(filepath.Join(danger, "keep.txt")); err != nil {
		t.Fatal("unrelated files lost", err)
	}
	seg, local := fixture(t, s)
	filename, err := s.materialize(ctx, local)
	if err != nil {
		t.Fatal(err)
	}
	key := "recordings/庭院 #1 %_cam-1/2026-12-10/16/分片.mkv"
	remote, err := s.saveCopy(ctx, seg, l, key, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, filepath.FromSlash(l.Prefix+"/"+key))); err != nil {
		t.Fatal(err)
	}
	if _, err = s.materialize(ctx, remote); err != nil {
		t.Fatal(err)
	}
	// Delete only the remote index, then reconstruct it from WebDAV manifests.
	_, _ = s.store.db.Exec("DELETE FROM locations WHERE id=?", remote.ID)
	if err = s.reindex(ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.store.location(remote.ID); err != nil {
		t.Fatal("reindex did not reconstruct location", err)
	}
	w := managementRequest(s, "GET", "libraries/"+l.ID+"/files", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), remote.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = managementRequest(s, "GET", "media/"+remote.ID+"/original", "")
	if w.Code != 200 || w.Body.String() != "recording fixture" {
		t.Fatal(w.Code, w.Body.String())
	}
	// WebDAV is remote: disk pressure on the host must not delete its footage.
	s.freeSpaceFn = func(string) (uint64, error) { return 0, nil }
	if quota, disk := s.libraryNeedsSpace(l, 1, 0); quota || disk {
		t.Fatal("remote library checked host disk space")
	}
	l.Writable = false
	if err = s.writeObject(ctx, l, "forbidden", strings.NewReader("x"), 1, ""); err == nil {
		t.Fatal("read-only write allowed")
	}
	if err = s.deleteObject(ctx, l, key); err == nil {
		t.Fatal("read-only delete allowed")
	}
	for _, key := range []string{"../escape", "/etc/passwd", "a/../../escape"} {
		if _, err = s.readObject(ctx, l, key); err == nil {
			t.Fatal("unsafe read allowed", key)
		}
	}
	body, _ := json.Marshal(map[string]any{"ids": []string{remote.ID}})
	w = managementRequest(s, "DELETE", "libraries/"+l.ID+"/files", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err = s.reindex(ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.store.location(remote.ID); err == nil {
		t.Fatal("deleted manifest resurrected index")
	}
	if _, _, err = s.store.location(local.ID); err != nil {
		t.Fatal("local copy deleted", err)
	}
	if _, err = os.Stat(filepath.Join(root, filepath.FromSlash(l.Prefix+"/"+key))); !os.IsNotExist(err) {
		t.Fatal("remote video not deleted", err)
	}
}

func TestWebDAVFailureKeepsStagingAndDeletesPartialUploads(t *testing.T) {
	s := testServer(t)
	var failMove atomic.Bool
	failMove.Store(true)
	endpoint, root := davFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "MOVE" && failMove.Load() {
			w.WriteHeader(507)
			return true
		}
		return false
	})
	l := addDAV(t, s, endpoint)
	dir := filepath.Join(s.cfg.DataDir, "stage", "cam-1", "dav")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "segment.mkv")
	_ = os.WriteFile(name, []byte("staged recording"), 0600)
	start := time.Now().UTC()
	p := pendingSegment{Segment: Segment{ID: "dav-staged", ChannelID: "cam-1", Start: start, End: start.Add(time.Minute)}, LibraryID: l.ID, Key: "recordings/cam/clip.mkv", Filename: name}
	if err := atomicJSON(name+".pending.json", p); err != nil {
		t.Fatal(err)
	}
	j := Job{ID: uid(), Kind: "ingest", Source: name + ".pending.json"}
	if err := s.executeJob(s.ctx, &j); err == nil {
		t.Fatal("failed MOVE accepted")
	}
	for _, file := range []string{name, name + ".pending.json"} {
		if _, err := os.Stat(file); err != nil {
			t.Fatal("only staged copy lost", err)
		}
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(d.Name(), ".writing-") {
			t.Error("partial upload leaked", path)
		}
		return err
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.readObject(ctx, l, "recordings/nope"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation not propagated", err)
	}
	failMove.Store(false)
	seg, loc := fixture(t, s)
	file, _ := s.materialize(s.ctx, loc)
	if _, err := s.saveCopy(s.ctx, seg, l, loc.Key, file); err != nil {
		t.Fatal("retry failed", err)
	}
}

func TestWebDAVRejectsRedirectAndEscapingHrefs(t *testing.T) {
	s := testServer(t)
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1); w.WriteHeader(200) }))
	defer other.Close()
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			http.Redirect(w, r, other.URL, 302)
			return
		}
		w.WriteHeader(207)
		_, _ = io.WriteString(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>`+other.URL+`/outside</d:href><d:propstat><d:prop><d:resourcetype/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
	}))
	defer remote.Close()
	l := addDAV(t, s, remote.URL)
	if _, err := s.readObject(s.ctx, l, "test"); err == nil {
		t.Fatal("redirect accepted")
	}
	c, err := s.webdav(l)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.manifests(s.ctx, func(string) error { return nil }); err == nil {
		t.Fatal("external href accepted")
	}
	if reached.Load() != 0 {
		t.Fatal("credentials or request sent to redirect target")
	}
	for _, endpoint := range []string{"http://user:pass@host/dav", "http://host/dav?secret=x", "http://host/dav#x", "file:///tmp", "https://host/a/../dav"} {
		if _, err = webdavEndpoint(endpoint); err == nil {
			t.Fatal("invalid endpoint accepted", endpoint)
		}
	}
	endpoint, _ := davFixture(t, nil)
	l = addDAV(t, s, endpoint)
	input := libraryInput{Library: l}
	input.ID = "different"
	input.Prefix = "录像/庭院 #1/nested"
	if err = s.validateLibrary(&input.Library); err == nil {
		t.Fatal("overlapping WebDAV roots accepted")
	}
	// An endpoint deeper in the same service must also be compared by full path.
	u, _ := url.Parse(l.Endpoint)
	u.Path += "/" + l.Prefix
	input.Endpoint = u.String()
	input.Prefix = "nested"
	if err = s.validateLibrary(&input.Library); err == nil {
		t.Fatal("overlap across endpoint paths accepted")
	}
}

func TestStorageCredentialsUIUpdatesSecretsExcludedFromStateAndBackups(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	endpoint, _ := davFixture(t, nil)
	input := map[string]any{"name": "页面 WebDAV", "type": "webdav", "endpoint": endpoint, "prefix": "footage", "username": "dav-user", "password": "test-only-dav-password", "writable": true}
	w, _ := identityRequest(t, s, admin, "POST", "libraries", input)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var l Library
	_ = json.Unmarshal(w.Body.Bytes(), &l)
	file := s.storageCredentialPath(l.ID)
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("insecure credentials file", err)
	}
	for _, path := range []string{"identity", "identity/storage"} {
		if info, err := os.Stat(filepath.Join(s.cfg.DataDir, path)); err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("insecure credentials directory", path, err)
		}
	}
	input["password"] = ""
	w, _ = identityRequest(t, s, admin, "PUT", "libraries/"+l.ID, input)
	if w.Code != 200 {
		t.Fatal("blank edit lost password", w.Code, w.Body.String())
	}
	if err := s.checkLibrary(s.ctx, l); err != nil {
		t.Fatal(err)
	}
	input["password"] = "test-only-rotated-password"
	w, _ = identityRequest(t, s, admin, "PUT", "libraries/"+l.ID, input)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	c, err := s.webdav(l)
	if err != nil || c.password != input["password"] {
		t.Fatal("cached password not rotated", err)
	}
	s3Input := map[string]any{"name": "页面 S3", "type": "s3", "endpoint": "http://127.0.0.1:19333", "bucket": "test-bucket", "prefix": "footage", "access_key": "test-access", "secret_key": "test-only-s3-secret", "session_token": "test-only-s3-token", "writable": true}
	w, _ = identityRequest(t, s, admin, "POST", "libraries", s3Input)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var s3lib Library
	_ = json.Unmarshal(w.Body.Bytes(), &s3lib)
	s3Input["secret_key"] = ""
	s3Input["session_token"] = ""
	w, _ = identityRequest(t, s, admin, "PUT", "libraries/"+s3lib.ID, s3Input)
	if w.Code != 200 {
		t.Fatal("blank edit lost S3 secret", w.Code, w.Body.String())
	}
	stored, err := s.storageCredential(s3lib)
	if err != nil || stored.SecretKey != "test-only-s3-secret" || stored.SessionToken != "test-only-s3-token" {
		t.Fatal("S3 credential retention failed", err)
	}
	s3Input["clear_session_token"] = true
	w, _ = identityRequest(t, s, admin, "PUT", "libraries/"+s3lib.ID, s3Input)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	stored, _ = s.storageCredential(s3lib)
	if stored.SessionToken != "" {
		t.Fatal("S3 session token not cleared")
	}
	w, _ = identityRequest(t, s, admin, "GET", "state", nil)
	assertNoStorageSecrets(t, w.Body.Bytes())
	j := Job{ID: uid(), Kind: "snapshot"}
	if err = s.createSnapshot(s.ctx, &j); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(j.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		r, _ := f.Open()
		raw, _ := io.ReadAll(r)
		r.Close()
		assertNoStorageSecrets(t, raw)
	}
	bundle, err := bundleFromStore(s.store)
	if err != nil {
		t.Fatal(err)
	}
	if err = validateBundle(bundle); err != nil {
		t.Fatal("WebDAV recovery bundle invalid", err)
	}
	w, _ = identityRequest(t, s, admin, "DELETE", "libraries/"+l.ID, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("deleted library left its password file", err)
	}
}

func assertNoStorageSecrets(t *testing.T, raw []byte) {
	t.Helper()
	for _, secret := range []string{"test-only-dav-password", "test-only-rotated-password", "test-only-s3-secret", "test-only-s3-token"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("storage secret exposed")
		}
	}
}

func TestWebDAVNativeReplayUsesRemoteVideo(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg not installed")
	}
	for _, mode := range []string{"atomic", "direct"} {
		t.Run(mode, func(t *testing.T) {
			s := testServer(t)
			endpoint, _ := davFixture(t, nil)
			l := addDAV(t, s, endpoint)
			l.WebDAVWriteMode = mode
			if err := s.store.put("libraries", l.ID, l); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			name := filepath.Join(s.cfg.DataDir, "dav-video.mkv")
			if raw, err := exec.CommandContext(ctx, s.cfg.FFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=5", "-t", "2", "-c:v", "libx264", name).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, raw)
			}
			start := time.Now().UTC()
			seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(2 * time.Second), Codec: "h264"}
			loc, err := s.saveCopy(ctx, seg, l, "recordings/cam/video.mkv", name)
			if err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(name)
			j := Job{ID: uid(), Kind: "replay", Source: loc.ID, PlaybackMode: "native"}
			if err = s.makeClip(ctx, &j); err != nil {
				t.Fatal(err)
			}
			raw, err := exec.CommandContext(ctx, s.cfg.FFprobe, "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,nb_read_frames", "-of", "json", j.Artifact).Output()
			if err != nil || !bytes.Contains(raw, []byte(`"h264"`)) || !bytes.Contains(raw, []byte(`"10"`)) {
				t.Fatalf("unplayable WebDAV replay: %v %s", err, raw)
			}
		})
	}
}

func TestWebDAVQuotaReclaimsOldRecordings(t *testing.T) {
	s := testServer(t)
	endpoint, _ := davFixture(t, nil)
	l := addDAV(t, s, endpoint)
	l.QuotaBytes = 20
	if err := s.store.put("libraries", l.ID, l); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(s.cfg.DataDir, "quota-dav.mkv")
	_ = os.WriteFile(name, []byte("ten-bytes!"), 0600)
	var first Location
	for i := 0; i < 3; i++ {
		start := time.Date(2026, 12, 1+i, 0, 0, 0, 0, time.UTC)
		seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(time.Minute), Codec: "h264"}
		loc, err := s.saveCopy(s.ctx, seg, l, "recordings/cam/"+seg.ID+".mkv", name)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = loc
		}
	}
	if _, _, err := s.store.location(first.ID); err == nil {
		t.Fatal("quota did not remove oldest remote location")
	}
	if _, err := s.readObject(s.ctx, l, first.Key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old remote file retained", err)
	}
	if err := s.reindex(s.ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.store.location(first.ID); err == nil {
		t.Fatal("pruned manifest resurrected footage")
	}
}

func TestS3PageCredentialsRoundTripAndRotation(t *testing.T) {
	endpoint := os.Getenv("JIANJIA_TEST_S3")
	if endpoint == "" {
		t.Skip("set JIANJIA_TEST_S3 for local S3 integration")
	}
	s := testServer(t)
	s.cfg.Credentials = nil
	input := map[string]any{"name": "页面 S3 实测", "type": "s3", "endpoint": endpoint, "bucket": "jianjia-page-" + uid(), "region": "us-east-1", "prefix": "footage", "path_style": true, "access_key": "test-only-access", "secret_key": "test-only-secret", "writable": true}
	raw, _ := json.Marshal(input)
	w := managementRequest(s, "POST", "libraries", string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var l Library
	_ = json.Unmarshal(w.Body.Bytes(), &l)
	c, err := s.s3(l)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	if err = c.MakeBucket(ctx, l.Bucket, minio.MakeBucketOptions{Region: l.Region}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		clean, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for o := range c.ListObjects(clean, l.Bucket, minio.ListObjectsOptions{Recursive: true}) {
			if o.Err == nil {
				_ = c.RemoveObject(clean, l.Bucket, o.Key, minio.RemoveObjectOptions{})
			}
		}
		_ = c.RemoveBucket(clean, l.Bucket)
	})
	if err = s.checkLibrary(ctx, l); err != nil {
		t.Fatal(err)
	}
	seg, local := fixture(t, s)
	name, _ := s.materialize(ctx, local)
	copy, err := s.saveCopy(ctx, seg, l, local.Key, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.materialize(ctx, copy); err != nil {
		t.Fatal(err)
	}
	input["secret_key"] = "test-only-rotated-secret"
	raw, _ = json.Marshal(input)
	w = managementRequest(s, "PUT", "libraries/"+l.ID, string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	next, err := s.s3(l)
	if err != nil || next == c {
		t.Fatal("S3 secret rotation reused old client", err)
	}
}
