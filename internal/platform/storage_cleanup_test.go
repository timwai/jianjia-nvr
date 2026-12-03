package platform

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHumanReadableRecordingKeyAndFolderCleanup(t *testing.T) {
	s := testServer(t)
	s.channels[0].Name = "客厅 · 镜头 1"
	_ = s.store.put("channels", s.channels[0].ID, s.channels[0])
	cfg := s.settings()
	cfg.Timezone = "Asia/Shanghai"
	_ = s.store.put("settings", "main", cfg)

	// 2026-12-02T16:36:05Z == 2026-12-03 00:36:05 +08:00 (crosses UTC date boundary).
	start := time.Date(2026, 12, 2, 16, 36, 5, 0, time.UTC)
	seg := Segment{
		ID:        "seg001",
		ChannelID: "cam-1",
		Start:     start,
		End:       start.Add(time.Minute),
		Codec:     "hevc",
		Width:     1920,
		Height:    1080,
	}
	key := s.recordingKey(seg, "")
	want := "recordings/客厅-镜头-1_cam-1/2026-12-03/00/20261203_003605-003705_seg001.mkv"
	if key != want {
		t.Fatalf("got key %q, want %q", key, want)
	}
	if !safeKey(key) {
		t.Fatalf("generated unsafe key %q", key)
	}

	sample := filepath.Join(s.cfg.DataDir, "readable.mkv")
	if err := os.WriteFile(sample, []byte("readable video payload"), 0600); err != nil {
		t.Fatal(err)
	}
	l := s.mustLibrary(t, "local")
	loc, err := s.saveCopy(context.Background(), seg, l, key, sample)
	if err != nil {
		t.Fatal(err)
	}

	w := managementRequest(s, "GET", "media/"+loc.ID+"/original", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if cd := w.Header().Get("Content-Disposition"); cd != "attachment; filename=20261203_003605-003705_seg001.mkv" {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}

	if err = s.reindex(context.Background(), l); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"ids": []string{loc.ID}})
	w = managementRequest(s, "DELETE", "libraries/local/files", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err = os.Stat(filepath.Join(l.Path, "recordings", "客厅-镜头-1_cam-1")); !os.IsNotExist(err) {
		t.Fatalf("empty camera/date/hour directories were not cleaned up: %v", err)
	}
}

func TestLibraryFilesTimeRangeCleanupAndChannelFilter(t *testing.T) {
	s := testServer(t)
	s.channels = append(s.channels, Channel{ID: "cam-2", DeviceID: "cam2", Name: "庭院", Stream: "yard", Alternatives: []string{"yard"}})
	for _, c := range s.channels {
		_ = s.store.put("channels", c.ID, c)
	}
	sample := filepath.Join(s.cfg.DataDir, "range.mkv")
	payload := []byte("0123456789abcdef")
	if err := os.WriteFile(sample, payload, 0600); err != nil {
		t.Fatal(err)
	}
	l := s.mustLibrary(t, "local")
	backup := addLocal(t, s, "backup")

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	save := func(id, ch string, offset time.Duration, lib Library) Location {
		seg := Segment{
			ID:        id,
			ChannelID: ch,
			Start:     base.Add(offset),
			End:       base.Add(offset + time.Minute),
			Codec:     "h264",
			Width:     1920,
			Height:    1080,
		}
		loc, err := s.saveCopy(context.Background(), seg, lib, s.recordingKey(seg, ""), sample)
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}

	keepBefore := save("before", "cam-1", 0, l)
	del1 := save("in-1", "cam-1", time.Hour, l)
	del2 := save("in-2", "cam-1", 2*time.Hour, l)
	backupCopy := save("in-1", "cam-1", time.Hour, backup)
	keepOtherCam := save("other-cam", "cam-2", time.Hour, l)
	keepAfter := save("after", "cam-1", 5*time.Hour, l)

	from := base.Add(30 * time.Minute).Format(time.RFC3339)
	to := base.Add(3 * time.Hour).Format(time.RFC3339)

	w := managementRequest(s, "GET", "libraries/local/files?channel=cam-1&from="+from+"&to="+to, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var listed struct {
		Total      int   `json:"total"`
		TotalBytes int64 `json:"total_bytes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 2 || listed.TotalBytes != int64(2*len(payload)) {
		t.Fatalf("unexpected range summary: %+v", listed)
	}

	// Reject ambiguous or invalid range payloads.
	for _, badBody := range []string{
		`{"ids":["` + del1.ID + `"],"from":"` + from + `","to":"` + to + `"}`,
		`{"from":"` + to + `","to":"` + from + `"}`,
		`{"from":"` + from + `"}`,
	} {
		if badResp := managementRequest(s, "DELETE", "libraries/local/files", badBody); badResp.Code != 400 {
			t.Fatalf("expected 400 for %s, got %d", badBody, badResp.Code)
		}
	}

	reqBody, _ := json.Marshal(map[string]any{
		"channel": "cam-1",
		"from":    from,
		"to":      to,
	})
	w = managementRequest(s, "DELETE", "libraries/local/files", string(reqBody))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var delResp struct {
		DeletedCount int   `json:"deleted_count"`
		FreedBytes   int64 `json:"freed_bytes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &delResp); err != nil {
		t.Fatal(err)
	}
	if delResp.DeletedCount != 2 || delResp.FreedBytes != int64(2*len(payload)) {
		t.Fatalf("unexpected delete result: %+v", delResp)
	}

	for _, gone := range []string{del1.ID, del2.ID} {
		if _, _, err := s.store.location(gone); err == nil {
			t.Fatalf("expected %s to be deleted", gone)
		}
	}
	for _, kept := range []string{keepBefore.ID, keepOtherCam.ID, keepAfter.ID, backupCopy.ID} {
		if _, _, err := s.store.location(kept); err != nil {
			t.Fatalf("expected %s to remain indexed: %v", kept, err)
		}
	}
}

func TestQuotaAndLowDiskSpaceAutoCleanEarliestDay(t *testing.T) {
	s := testServer(t)
	cfg := s.settings()
	cfg.Timezone = "Asia/Shanghai"
	_ = s.store.put("settings", "main", cfg)

	sample := filepath.Join(s.cfg.DataDir, "chunk.mkv")
	payload := []byte(strings.Repeat("v", 100))
	if err := os.WriteFile(sample, payload, 0600); err != nil {
		t.Fatal(err)
	}
	l := s.mustLibrary(t, "local")
	zone, _ := time.LoadLocation("Asia/Shanghai")

	saveAt := func(id string, y int, m time.Month, d, h int) Location {
		start := time.Date(y, m, d, h, 0, 0, 0, zone).UTC()
		seg := Segment{
			ID:        id,
			ChannelID: "cam-1",
			Start:     start,
			End:       start.Add(time.Minute),
			Codec:     "hevc",
			Width:     1920,
			Height:    1080,
		}
		curr := s.mustLibrary(t, "local")
		loc, err := s.saveCopy(context.Background(), seg, curr, s.recordingKey(seg, ""), sample)
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}

	day1Morning := saveAt("d1-a", 2026, 12, 1, 8)
	day1Night := saveAt("d1-b", 2026, 12, 1, 22)
	day2Noon := saveAt("d2-a", 2026, 12, 2, 12)

	// 300 bytes currently used; cap quota at 250 bytes so adding 100 bytes on Dec 3
	// must purge the entire earliest day (2026-12-01, 200 bytes -> 100 + 100 <= 250).
	l = s.mustLibrary(t, "local")
	l.QuotaBytes = 250
	if err := s.store.put("libraries", l.ID, l); err != nil {
		t.Fatal(err)
	}

	day3Morning := saveAt("d3-a", 2026, 12, 3, 9)

	for _, gone := range []string{day1Morning.ID, day1Night.ID} {
		if _, _, err := s.store.location(gone); err == nil {
			t.Fatalf("earliest day segment %s was not cleaned up", gone)
		}
	}
	for _, kept := range []string{day2Noon.ID, day3Morning.ID} {
		if _, _, err := s.store.location(kept); err != nil {
			t.Fatalf("newer day segment %s was unexpectedly removed: %v", kept, err)
		}
	}
	if _, err := os.Stat(filepath.Join(l.Path, "recordings", "门口_cam-1", "2026-12-01")); !os.IsNotExist(err) {
		t.Fatalf("earliest day folder still exists: %v", err)
	}

	// Now test physical disk low-space reclamation (< 128 MB + needed) via freeSpaceFn:
	// When 2026-12-02 is still present, report low free space; once 2026-12-02 is removed, report 512 MB free.
	l = s.mustLibrary(t, "local")
	l.QuotaBytes = 0
	_ = s.store.put("libraries", l.ID, l)
	s.freeSpaceFn = func(path string) (uint64, error) {
		if path == l.Path && s.libraryUsed(l.ID) >= 200 {
			return 64 << 20, nil
		}
		return 512 << 20, nil
	}
	defer func() { s.freeSpaceFn = nil }()

	day3Noon := saveAt("d3-b", 2026, 12, 3, 12)
	if _, _, err := s.store.location(day2Noon.ID); err == nil {
		t.Fatal("low disk space did not clean earliest remaining day 2026-12-02")
	}
	if _, _, err := s.store.location(day3Morning.ID); err != nil {
		t.Fatal("current day recording was lost", err)
	}
	if _, _, err := s.store.location(day3Noon.ID); err != nil {
		t.Fatal("new recording after disk cleanup was not saved", err)
	}

	// Verify pending/failed backup still protects source footage from auto-cleanup.
	l = s.mustLibrary(t, "local")
	l.QuotaBytes = 150
	_ = s.store.put("libraries", l.ID, l)
	backup := addLocal(t, s, "backup-protected")
	_ = s.store.put("jobs", "failed-backup", Job{ID: "failed-backup", Kind: "copy", State: "failed", Source: l.ID, Target: backup.ID})
	start := time.Date(2026, 12, 4, 9, 0, 0, 0, zone).UTC()
	seg := Segment{ID: "d4-blocked", ChannelID: "cam-1", Start: start, End: start.Add(time.Minute), Codec: "hevc"}
	if _, err := s.saveCopy(context.Background(), seg, l, s.recordingKey(seg, ""), sample); err == nil {
		t.Fatal("expected quota error when earliest day is protected by failed backup")
	}
	if _, _, err := s.store.location(day3Morning.ID); err != nil {
		t.Fatal("auto-cleanup deleted segment needed by failed backup")
	}
}
