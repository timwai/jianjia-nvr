package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Opt-in real-server check. Only a uniquely named temporary directory receives
// generated test media. Credentials are read from an existing private file.
func TestExternalDAVNativeRangeReplay(t *testing.T) {
	endpoint, credentialFile := os.Getenv("JIANJIA_TEST_DAV"), os.Getenv("JIANJIA_TEST_DAV_CREDENTIAL_FILE")
	if endpoint == "" || credentialFile == "" {
		t.Skip("set JIANJIA_TEST_DAV and JIANJIA_TEST_DAV_CREDENTIAL_FILE")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg not installed")
	}
	raw, err := os.ReadFile(credentialFile)
	var credential Credential
	if err != nil || json.Unmarshal(raw, &credential) != nil {
		t.Fatal("test credential unavailable")
	}
	s := testServer(t)
	s.cfg.Credentials["external-dav"] = credential
	l := Library{ID: uid(), Name: "External DAV test", Type: "webdav", Endpoint: endpoint, Prefix: "video/.checks/jianjia-test-" + uid(), Writable: true, WebDAVWriteMode: "direct", CredentialRef: "external-dav"}
	if err = s.validateLibrary(&l); err != nil {
		t.Fatal(err)
	}
	_ = s.store.put("libraries", l.ID, l)
	ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
	defer cancel()
	key := "generated.mkv"
	t.Cleanup(func() {
		clean, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		for _, name := range []string{key + ".meta.json", key} {
			if err := s.deleteObject(clean, l, name); err != nil {
				t.Errorf("temporary test object cleanup failed: %v", err)
			}
		}
		client, err := s.webdav(l)
		if err != nil {
			return
		}
		// This directory was newly allocated solely for this test. A cloud
		// directory cache can still list the just-deleted objects; deleting
		// the owned directory also removes that stale empty fixture container.
		response, err := client.request(clean, "DELETE", client.objectURL("", true), nil, 0, nil)
		if err != nil {
			t.Errorf("temporary test directory cleanup failed: %v", err)
			return
		}
		closeWebDAVResponse(response)
		if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusOK && response.StatusCode != http.StatusNotFound {
			t.Error("temporary test directory cleanup failed")
		}

	})
	source := filepath.Join(s.cfg.DataDir, "generated.mkv")
	if err = exec.CommandContext(ctx, s.cfg.FFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=10", "-t", "8", "-c:v", "libx264", "-g", "10", source).Run(); err != nil {
		t.Fatal("generate media", err)
	}
	start := time.Now()
	seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(8 * time.Second), Codec: "h264"}
	loc, err := s.saveCopy(ctx, seg, l, key, source)
	if err != nil {
		t.Fatal("verified upload", err)
	}
	object, err := s.openReplayObject(ctx, l, loc)
	if err != nil {
		t.Fatal("Range support", err)
	}
	var sample [16]byte
	if _, err = object.ReadAt(sample[:], 20); err != nil {
		t.Fatal(err)
	}
	if dav, ok := object.(*davRangeFile); ok {
		redirected := !sameReadOrigin(dav.link.url, dav.client.base)
		t.Log("Read follows signed redirect:", redirected)
		if os.Getenv("JIANJIA_TEST_DAV_EXPECT_REDIRECT") == "1" && !redirected {
			object.Close()
			t.Fatal("expected real 302 redirect was not exercised")
		}
	}
	object.Close()
	j := Job{ID: uid(), Kind: "replay", Source: loc.ID, PlaybackMode: "native", State: "running"}
	began := time.Now()
	if err = s.makeClip(ctx, &j); err != nil {
		t.Fatal("native HLS", err)
	}
	t.Log("Remote native replay generation:", time.Since(began).Round(time.Millisecond))
	f, err := os.Open(j.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	playlist, _ := io.ReadAll(f)
	f.Close()
	if len(playlist) == 0 || !replayArtifactExists(j) {
		t.Fatal("incomplete HLS")
	}
	if _, err = s.probe(ctx, j.Artifact); err != nil {
		t.Fatal("unplayable HLS", err)
	}
}

// Read-only diagnostic of an existing archived recording; never writes to the
// remote library. All generated media and diagnostics live in t.TempDir.
func TestExternalExistingDAVReplay(t *testing.T) {
	endpoint, credFile, key := os.Getenv("JIANJIA_TEST_DAV"), os.Getenv("JIANJIA_TEST_DAV_CREDENTIAL_FILE"), os.Getenv("JIANJIA_TEST_DAV_EXISTING_KEY")
	if endpoint == "" || credFile == "" || key == "" {
		t.Skip("requires explicit existing-recording test configuration")
	}
	s := testServer(t)
	var credential Credential
	raw, err := os.ReadFile(credFile)
	if err != nil || json.Unmarshal(raw, &credential) != nil {
		t.Fatal("credential unavailable")
	}
	s.cfg.Credentials["external-dav"] = credential
	l := Library{ID: uid(), Name: "Read-only existing DAV", Type: "webdav", Endpoint: endpoint, Prefix: "video", CredentialRef: "external-dav"}
	if err = s.validateLibrary(&l); err != nil {
		t.Fatal(err)
	}
	_ = s.store.put("libraries", l.ID, l)
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
	defer cancel()
	c, err := s.webdav(l)
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.read(ctx, key+".meta.json")
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&m)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	m.Location.LibraryID = l.ID
	m.Location.ID = stable(l.ID + ":" + key)
	m.Location.State = "verified"
	if err = s.store.saveSegment(m.Segment, m.Location); err != nil {
		t.Fatal(err)
	}
	// First verify the entire range path against the archived digest.
	input, closeSource, err := s.remoteReplaySource(ctx, l, m.Location)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(input)
	if err != nil {
		closeSource()
		t.Fatal(err)
	}
	h := sha256.New()
	n, err := io.Copy(h, response.Body)
	response.Body.Close()
	closeSource()
	if err != nil || n != m.Location.Size || hex.EncodeToString(h.Sum(nil)) != m.Location.SHA256 {
		t.Fatal("range path checksum mismatch", err)
	}
	t.Log("Range path complete SHA-256 matches")
	ffmpeg, err := exec.LookPath(s.cfg.FFmpeg)
	if err != nil {
		t.Fatal(err)
	}
	stderr := filepath.Join(s.cfg.DataDir, "ffmpeg.stderr")
	wrapper := filepath.Join(s.cfg.DataDir, "diagnostic-ffmpeg")
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
	_ = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+quote(ffmpeg)+" \"$@\" 2> "+quote(stderr)+"\n"), 0700)
	s.cfg.FFmpeg = wrapper
	j := Job{ID: uid(), Kind: "replay", Source: m.Location.ID, PlaybackMode: "native", State: "running"}
	if err = s.makeClip(ctx, &j); err != nil {
		detail, _ := os.ReadFile(stderr)
		t.Fatalf("native replay: %v; diagnostic: %s", err, regexp.MustCompile(`http://127\.0\.0\.1:[^\s]+`).ReplaceAll(detail, []byte("[loopback media]")))
	}
	t.Log("Existing recording native HLS generated")
}
