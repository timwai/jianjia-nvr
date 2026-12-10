package platform

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteReplayRangesReuseChunksAndClose(t *testing.T) {
	s := testServer(t)
	var enabled atomic.Bool
	var gets atomic.Int32
	endpoint, _ := davFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if enabled.Load() && r.Method == "GET" {
			if r.Header.Get("Range") == "" {
				t.Error("whole-object GET during playback")
			}
			gets.Add(1)
		}
		return false
	})
	l := addDAV(t, s, endpoint)
	raw := bytes.Repeat([]byte("0123456789"), 200000)
	name := filepath.Join(s.cfg.DataDir, "remote-input.mkv")
	_ = os.WriteFile(name, raw, 0600)
	start := time.Now()
	seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(time.Minute), Codec: "h264"}
	loc, err := s.saveCopy(s.ctx, seg, l, "recordings/remote.mkv", name)
	if err != nil {
		t.Fatal(err)
	}
	enabled.Store(true)
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	input, closeSource, err := s.remoteReplaySource(ctx, l, loc)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSource()
	for repeat := 0; repeat < 2; repeat++ {
		req, _ := http.NewRequest("GET", input, nil)
		req.Header.Set("Range", "bytes=700000-700031")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 206 || !bytes.Equal(body, raw[700000:700032]) {
			t.Fatal("wrong ranged bytes", resp.StatusCode)
		}
	}
	// One GET probes support, another sniffs the content, another reads the range.
	if gets.Load() > 3 {
		t.Fatal("cached range fetched repeatedly", gets.Load())
	}
	req, _ := http.NewRequest("HEAD", input, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.ContentLength != loc.Size {
		t.Fatal("size unavailable")
	}
	before := gets.Load()
	cancel()
	closeSource()
	if r, err := http.Get(input); err == nil {
		r.Body.Close()
		t.Fatal("closed playback capability still accessible")
	}
	if gets.Load() != before {
		t.Fatal("closed source fetched more data")
	}
	if files, _ := filepath.Glob(filepath.Join(s.cfg.DataDir, "cache", "*.mkv")); len(files) != 0 {
		t.Fatal("range playback materialized complete object")
	}
}
func TestRemoteReplayRangeFallbackAndFullCacheReuse(t *testing.T) {
	s := testServer(t)
	var ignoreRanges atomic.Bool
	var requests atomic.Int32
	payload := []byte("previously verified recording")
	endpoint, _ := davFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if ignoreRanges.Load() && r.Method == "GET" {
			requests.Add(1)
			w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
			_, _ = w.Write(payload)
			return true
		}
		return false
	})
	l := addDAV(t, s, endpoint)
	name := filepath.Join(s.cfg.DataDir, "fallback.mkv")
	_ = os.WriteFile(name, payload, 0600)
	start := time.Now()
	seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(time.Minute), Codec: "h264"}
	loc, err := s.saveCopy(s.ctx, seg, l, "recordings/fallback.mkv", name)
	if err != nil {
		t.Fatal(err)
	}
	seg.Locations = []Location{loc}
	ignoreRanges.Store(true)
	input, closeSource, err := s.replaySource(s.ctx, seg)
	if err != nil {
		t.Fatal(err)
	}
	closeSource()
	if strings.HasPrefix(input, "http") {
		t.Fatal("Range-ignoring server not materialized")
	}
	before := requests.Load()
	second, closeSecond, err := s.replaySource(s.ctx, seg)
	if err != nil {
		t.Fatal(err)
	}
	closeSecond()
	if second != input || requests.Load() != before {
		t.Fatal("verified full cache not reused")
	}
}

func TestRealRemoteNativeReplayReadyBeforeCompletion(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg not installed")
	}
	s := testServer(t)
	var ranged atomic.Int32
	var countReads atomic.Bool
	endpoint, _ := davFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if countReads.Load() && r.Method == "GET" {
			if r.Header.Get("Range") != "" {
				ranged.Add(1)
			} else {
				t.Error("native replay downloaded full object")
			}
		}
		return false
	})
	l := addDAV(t, s, endpoint)
	ctx, cancel := context.WithTimeout(s.ctx, 25*time.Second)
	defer cancel()
	name := filepath.Join(s.cfg.DataDir, "native-remote.mkv")
	if raw, err := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=10", "-t", "8", "-c:v", "libx264", "-g", "10", name).CombinedOutput(); err != nil {
		t.Fatal(err, string(raw))
	}
	start := time.Now()
	seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(8 * time.Second), Codec: "h264"}
	loc, err := s.saveCopy(ctx, seg, l, "recordings/native-remote.mkv", name)
	if err != nil {
		t.Fatal(err)
	}
	countReads.Store(true)
	wrapper := filepath.Join(s.cfg.DataDir, "paced-ffmpeg")
	_ = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec '"+strings.ReplaceAll(ffmpeg, "'", "'\\''")+"' -readrate 1 \"$@\"\n"), 0700)
	s.cfg.FFmpeg = wrapper
	j := Job{ID: uid(), Kind: "replay", Source: loc.ID, PlaybackMode: "native", State: "running"}
	done := make(chan error, 1)
	go func() { done <- s.makeClip(ctx, &j) }()
	ready := false
	for !ready {
		select {
		case err := <-done:
			t.Fatalf("replay completed before first playable segment: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(30 * time.Millisecond):
			var current Job
			if s.store.get("jobs", j.ID, &current) == nil {
				public := s.publicJob(current)
				ready = public.Ready && public.PlaybackFormat == "hls"
			}
		}
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if ranged.Load() == 0 {
		t.Fatal("remote Range unused")
	}
	probe, err := s.probe(ctx, j.Artifact)
	if err != nil || len(probe.Streams) == 0 || probe.Streams[0].CodecName != "h264" {
		t.Fatal("unplayable original HLS", err)
	}
	if !replayArtifactExists(j) {
		t.Fatal("complete HLS not reusable")
	}
	_ = os.Remove(filepath.Join(filepath.Dir(j.Artifact), "init.mp4"))
	if replayArtifactExists(j) {
		t.Fatal("broken HLS cache reusable")
	}
}

func assertReplayRange(t *testing.T, s *Server, l Library, loc Location) {
	t.Helper()
	input, closeSource, err := s.remoteReplaySource(s.ctx, l, loc)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSource()
	req, _ := http.NewRequest("GET", input, nil)
	req.Header.Set("Range", "bytes=2-8")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 206 || string(raw) != "cording" {
		t.Fatal("remote range mismatch", response.StatusCode, string(raw), err)
	}
}
