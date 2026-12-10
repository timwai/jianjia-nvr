package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReplayModeCacheAndPendingDeduplication(t *testing.T) {
	s := testServer(t)
	_, loc := fixture(t, s)
	a, e := s.newJob(Job{Kind: "replay", Source: loc.ID, Owner: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := s.newJob(Job{Kind: "replay", Source: loc.ID, Owner: "alice", PlaybackMode: "compatible"})
	if e != nil || a.ID != b.ID {
		t.Fatal("pending compatible work was duplicated", e)
	}
	n, e := s.newJob(Job{Kind: "replay", Source: loc.ID, Owner: "alice", PlaybackMode: "native"})
	if e != nil || n.ID == a.ID {
		t.Fatal("native reused an incompatible artifact", e)
	}
	other, _ := s.newJob(Job{Kind: "replay", Source: loc.ID, Owner: "bob", PlaybackMode: "native"})
	if other.ID == n.ID {
		t.Fatal("cross-user artifact ownership was reused")
	}
	n.State, n.Artifact = "completed", filepath.Join(s.cfg.DataDir, "ready.mp4")
	if e = os.WriteFile(n.Artifact, []byte("ready"), 0600); e != nil {
		t.Fatal(e)
	}
	_ = s.store.put("jobs", n.ID, n)
	cached, _ := s.newJob(Job{Kind: "replay", Source: loc.ID, Owner: "alice", PlaybackMode: "native"})
	if cached.ID != n.ID {
		t.Fatal("ready native clip was not reused")
	}
	_ = os.Remove(n.Artifact)
	missing, _ := s.newJob(Job{Kind: "replay", Source: loc.ID, Owner: "alice", PlaybackMode: "native"})
	if missing.ID == n.ID {
		t.Fatal("missing artifact was reused")
	}
	if s.validateJob(Job{Kind: "replay", Source: loc.ID, PlaybackMode: "invalid"}) == nil {
		t.Fatal("invalid playback mode accepted")
	}
}

func TestStreamingReplayAccessAndSeekIsolation(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	member := addIdentity(t, s, admin, "stream-member", "member", []string{"cam-1"})
	c := loginIdentity(t, s, member.Username)
	seg, loc := fixture(t, s)
	zero, e := s.newJob(Job{Kind: "replay", Source: loc.ID, PlaybackMode: "stream", Owner: member.ID})
	if e != nil {
		t.Fatal(e)
	}
	seek, e := s.newJob(Job{Kind: "replay", Source: loc.ID, PlaybackMode: "stream", Owner: member.ID, Start: seg.Start.Add(10 * time.Second)})
	if e != nil || zero.ID == seek.ID {
		t.Fatal("seek reused the wrong timeline", e)
	}
	if _, e = s.newJob(Job{Kind: "replay", Source: loc.ID, PlaybackMode: "stream", Start: seg.End}); e == nil {
		t.Fatal("out-of-bounds playback accepted")
	}
	dir := filepath.Join(s.cfg.DataDir, "exports", zero.ID)
	_ = os.MkdirAll(dir, 0700)
	zero.Artifact, zero.State, zero.ChannelID = filepath.Join(dir, "index.m3u8"), "running", "cam-1"
	_ = os.WriteFile(zero.Artifact, []byte("#EXTM3U\n#EXTINF:2,\nsegment-000000.m4s\n"), 0600)
	_ = os.WriteFile(filepath.Join(dir, "init.mp4"), []byte("init"), 0600)
	_ = os.WriteFile(filepath.Join(dir, "segment-000000.m4s"), []byte("fragment"), 0600)
	_ = s.store.put("jobs", zero.ID, zero)
	for _, file := range []string{"index.m3u8", "init.mp4", "segment-000000.m4s"} {
		w, _ := identityRequest(t, s, c, "GET", "jobs/"+zero.ID+"/hls/"+file, nil)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("running stream unavailable or cacheable", file, w.Code)
		}
	}
	w, _ := identityRequest(t, s, c, "GET", "jobs/"+zero.ID, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":true`) || strings.Contains(w.Body.String(), dir) {
		t.Fatal("readiness or path isolation", w.Body.String())
	}
	w, _ = identityRequest(t, s, nil, "GET", "jobs/"+zero.ID+"/hls/init.mp4", nil)
	if w.Code != 401 {
		t.Fatal("anonymous stream allowed", w.Code)
	}
	zero.PlaybackMode = "native"
	_ = s.store.put("jobs", zero.ID, zero)
	w, _ = identityRequest(t, s, c, "GET", "jobs/"+zero.ID+"/hls/index.m3u8", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "#EXT-X-START:TIME-OFFSET=0") {
		t.Fatal("native HLS not served from beginning", w.Code, w.Body.String())
	}
	zero.Owner = "another-user"
	_ = s.store.put("jobs", zero.ID, zero)
	w, _ = identityRequest(t, s, c, "GET", "jobs/"+zero.ID+"/hls/init.mp4", nil)
	if w.Code != 403 {
		t.Fatal("foreign stream readable", w.Code)
	}
	for _, file := range []string{"../accounts.db", "index.m3u8.tmp", "segment-1.m4s", "video.mp4"} {
		w := httptest.NewRecorder()
		s.serveReplayHLS(w, httptest.NewRequest("GET", "http://localhost/", nil), zero.ID, file)
		if w.Code != 404 {
			t.Fatal("unapproved stream file served", file, w.Code)
		}
	}
}

func TestRealStreamingReplayIsPlayableBeforeCompletion(t *testing.T) {
	ffmpeg, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("FFmpeg not installed")
	}
	s := testServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	name := filepath.Join(s.cfg.DataDir, "stream-source.mkv")
	if e = exec.CommandContext(ctx, ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=10", "-t", "8", "-c:v", "libx264", name).Run(); e != nil {
		t.Fatal(e)
	}
	l, _ := s.library("local")
	start := time.Now().UTC()
	seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(8 * time.Second), Codec: "h264"}
	loc, e := s.saveCopy(ctx, seg, l, "recordings/cam-1/stream.mkv", name)
	if e != nil {
		t.Fatal(e)
	}
	// Pace input to prove that playback is exposed while the encoder is running.
	wrapper := filepath.Join(s.cfg.DataDir, "paced-ffmpeg")
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec '"+strings.ReplaceAll(ffmpeg, "'", "'\\''")+"' -readrate 1 \"$@\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	s.cfg.FFmpeg = wrapper
	j := Job{ID: uid(), Kind: "replay", Source: loc.ID, PlaybackMode: "stream", State: "running", Start: start.Add(2 * time.Second)}
	done := make(chan error, 1)
	go func() { done <- s.makeClip(ctx, &j) }()
	ready := false
	for !ready {
		select {
		case e := <-done:
			t.Fatalf("encoder finished before running playback was ready: %v", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
			var current Job
			if s.store.get("jobs", j.ID, &current) == nil && s.publicJob(current).Ready {
				ready = true
			}
		}
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	info, e := s.probe(ctx, j.Artifact)
	if e != nil || len(info.Streams) == 0 || info.Streams[0].CodecName != "h264" {
		t.Fatal("stream not decodable", info, e)
	}
	playlist, _ := os.ReadFile(j.Artifact)
	if !strings.Contains(string(playlist), "#EXT-X-ENDLIST") {
		t.Fatal("stream has no completed ending")
	}
}

func TestReplayStatusOwnershipAndPathIsolation(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	member := addIdentity(t, s, admin, "replay-member", "member", []string{"cam-1"})
	c := loginIdentity(t, s, member.Username)
	j := Job{ID: uid(), Kind: "replay", ChannelID: "cam-1", Owner: member.ID, Artifact: "/private/video.mp4"}
	_ = s.store.put("jobs", j.ID, j)
	w, _ := identityRequest(t, s, c, "GET", "jobs/"+j.ID, nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), j.Artifact) {
		t.Fatal("status exposed artifact path", w.Code)
	}
	j.Owner = "another-user"
	_ = s.store.put("jobs", j.ID, j)
	w, _ = identityRequest(t, s, c, "GET", "jobs/"+j.ID, nil)
	if w.Code != http.StatusForbidden {
		t.Fatal("foreign job readable", w.Code)
	}
	j.Owner, j.ChannelID = member.ID, "cam-2"
	_ = s.store.put("jobs", j.ID, j)
	w, _ = identityRequest(t, s, c, "GET", "jobs/"+j.ID, nil)
	if w.Code != http.StatusForbidden {
		t.Fatal("revoked channel job readable", w.Code)
	}
}

func TestMediaProgressHandlesSplitRecords(t *testing.T) {
	var times []time.Duration
	w := mediaProgressWriter{update: func(d time.Duration) { times = append(times, d) }}
	for _, part := range []string{"out_time_us=NA\nout_time_", "us=1500", "000\nframe=40\nout_time_us=1600000\n", "out_time_us=3200000\n"} {
		_, _ = w.Write([]byte(part))
	}
	if len(times) != 2 || times[0] != 1500*time.Millisecond || times[1] != 3200*time.Millisecond {
		t.Fatal(times)
	}
}

func TestRealNativeReplayPreservesVideoAndNormalizesAudio(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("FFmpeg not installed")
	}
	for _, codec := range []string{"hevc", "h264"} {
		t.Run(codec, func(t *testing.T) {
			s := testServer(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			name := filepath.Join(s.cfg.DataDir, "native.mkv")
			encoder := "libx264"
			if codec == "hevc" {
				encoder = "libx265"
			}
			if e := exec.CommandContext(ctx, s.cfg.FFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=10", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "3", "-c:v", encoder, "-threads", "2", "-c:a", "libopus", name).Run(); e != nil {
				t.Fatal(e)
			}
			l, _ := s.library("local")
			start := time.Now().UTC()
			seg := Segment{ID: uid(), ChannelID: "cam-1", Start: start, End: start.Add(3 * time.Second), Codec: codec}
			loc, e := s.saveCopy(ctx, seg, l, "recordings/cam-1/native.mkv", name)
			if e != nil {
				t.Fatal(e)
			}
			j := Job{ID: uid(), Kind: "replay", Source: loc.ID, PlaybackMode: "native"}
			if e = s.makeClip(ctx, &j); e != nil {
				t.Fatal(e)
			}
			probe, e := exec.CommandContext(ctx, s.cfg.FFprobe, "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,codec_tag_string,nb_read_frames", "-of", "json", j.Artifact).Output()
			if e != nil {
				t.Fatal(e)
			}
			var info struct {
				Streams []struct {
					Codec  string `json:"codec_name"`
					Tag    string `json:"codec_tag_string"`
					Frames string `json:"nb_read_frames"`
				}
			}
			if e = json.Unmarshal(probe, &info); e != nil {
				t.Fatal(e)
			}
			if len(info.Streams) != 2 || info.Streams[0].Codec != codec || info.Streams[0].Frames != "30" || info.Streams[1].Codec != "aac" {
				t.Fatalf("native video changed or audio unusable: %s", probe)
			}
			if codec == "hevc" && info.Streams[0].Tag != "hvc1" {
				t.Fatal("HEVC sample entry is not browser compatible", info)
			}
		})
	}
}
