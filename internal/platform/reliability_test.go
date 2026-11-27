package platform

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFailedIngestKeepsOnlyCopyAndRetryIsIdempotent(t *testing.T) {
	s := testServer(t)
	dir := filepath.Join(s.cfg.DataDir, "stage", "cam-1", "run")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	filename := filepath.Join(dir, "00000000.mkv")
	_ = os.WriteFile(filename, []byte("retained data"), 0600)
	seg := Segment{ID: "pending-segment", ChannelID: "cam-1", Start: time.Now().UTC(), End: time.Now().UTC().Add(time.Minute), Codec: "hevc"}
	p := pendingSegment{Segment: seg, LibraryID: "local", Key: "recordings/cam-1/pending.mkv", Filename: filename}
	if e := atomicJSON(filename+".pending.json", p); e != nil {
		t.Fatal(e)
	}
	l, _ := s.library("local")
	l.QuotaBytes = 1
	_ = s.store.put("libraries", l.ID, l)
	j := Job{ID: uid(), Kind: "ingest", Source: filename + ".pending.json"}
	if e := s.executeJob(context.Background(), &j); e == nil {
		t.Fatal("ingest exceeded quota")
	}
	if _, e := os.Stat(filename); e != nil {
		t.Fatal("failed ingest removed source")
	}
	l.QuotaBytes = 1000
	_ = s.store.put("libraries", l.ID, l)
	s.setHealth("cam-1", func(h *Health) { h.LastDecode = time.Now(); h.DecodeResult = "passed" })
	if e := s.executeJob(context.Background(), &j); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filename); !os.IsNotExist(e) {
		t.Fatal("verified source was not released")
	}
	rows, e := s.store.segments("cam-1", "", time.Time{}, time.Time{})
	if e != nil || len(rows) != 1 {
		t.Fatal("retry duplicated segment", e)
	}
}
func TestRetentionLeavesAnotherLibraryCopy(t *testing.T) {
	s := testServer(t)
	seg, loc := fixture(t, s)
	backup := addLocal(t, s, "backup")
	name, e := s.materialize(context.Background(), loc)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.saveCopy(context.Background(), seg, backup, loc.Key, name); e != nil {
		t.Fatal(e)
	}
	l, _ := s.library("local")
	l.RetentionDays = 1
	_ = s.store.put("libraries", l.ID, l)
	s.prune(context.Background(), l)
	rows, e := s.store.segments("cam-1", "", time.Time{}, time.Time{})
	if e != nil || len(rows) != 1 || len(rows[0].Locations) != 1 || rows[0].Locations[0].LibraryID != "backup" {
		t.Fatal("retention affected other library", rows, e)
	}
}
func TestRecoverClosedSegmentAfterCrash(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("FFmpeg not installed")
	}
	s := testServer(t)
	dir := filepath.Join(s.cfg.DataDir, "stage", "cam-1", "crashed-run")
	_ = os.MkdirAll(dir, 0700)
	filename := filepath.Join(dir, "00000000.mkv")
	if e := exec.Command(s.cfg.FFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=5", "-t", "1", "-c:v", "libx264", filename).Run(); e != nil {
		t.Fatal(e)
	}
	anchor := time.Now().UTC().Add(-time.Minute)
	_ = atomicJSON(filepath.Join(dir, "session.json"), recordingSession{ChannelID: "cam-1", LibraryID: "local", Anchor: anchor})
	_ = os.WriteFile(filepath.Join(dir, "segments.csv"), []byte("00000000.mkv,0.000000,1.000000\n"), 0600)
	s.recoverPending()
	s.recoverPending()
	jobs, e := readAll[Job](s.store, "jobs")
	if e != nil || len(jobs) != 1 {
		t.Fatal("recovery queue not idempotent", jobs, e)
	}
	if e = s.executeJob(context.Background(), &jobs[0]); e != nil {
		t.Fatal(e)
	}
	rows, e := s.store.segments("cam-1", "", time.Time{}, time.Time{})
	if e != nil || len(rows) != 1 || !rows[0].Start.Equal(anchor) {
		t.Fatal("session clock not preserved", rows, e)
	}
}
func TestExportRejectsRecordingGap(t *testing.T) {
	s := testServer(t)
	seg, loc := fixture(t, s)
	second := seg
	second.ID = "after-gap"
	second.Start = seg.End.Add(10 * time.Second)
	second.End = second.Start.Add(time.Minute)
	loc.ID = "after-gap"
	loc.SegmentID = second.ID
	loc.Key = "after-gap.mkv"
	if e := s.store.saveSegment(second, loc); e != nil {
		t.Fatal(e)
	}
	j := Job{ID: uid(), Kind: "export", ChannelID: "cam-1", Start: seg.Start, End: second.End}
	if e := s.makeClip(context.Background(), &j); e == nil || !strings.Contains(e.Error(), "缺口") {
		t.Fatal("silently compressed gap", e)
	}
}
