package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRecoveryRejectsChangedConfiguration(t *testing.T) {
	s := testServer(t)
	j := Job{ID: uid(), Kind: "snapshot"}
	if e := s.createSnapshot(context.Background(), &j); e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(j.Artifact)
	if e != nil {
		t.Fatal(e)
	}
	preview, e := s.stageRecovery(f)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	v := s.settings()
	v.QuietStart = "22:00"
	v.QuietEnd = "06:00"
	_ = s.store.put("settings", "main", v)
	if _, e = s.applyRecovery(preview.ID); e == nil || !strings.Contains(e.Error(), "配置已变化") {
		t.Fatal("stale preview accepted", e)
	}
}

func TestTimelineScanDoesNotTruncateBackups(t *testing.T) {
	s := testServer(t)
	tx, e := s.store.db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 10003; i++ {
		id := fmt.Sprintf("segment-%05d", i)
		seg := Segment{ID: id, ChannelID: "cam-1", Start: start, End: start.Add(time.Minute)}
		b, _ := json.Marshal(seg)
		if _, e = tx.Exec("INSERT INTO segments(id,channel,start,end,data) VALUES(?,?,?,?,?)", id, seg.ChannelID, start.Format(indexTimeFormat), seg.End.Format(indexTimeFormat), b); e != nil {
			t.Fatal(e)
		}
		lib := "local"
		if i%2 == 0 {
			lib = "subset"
		}
		loc := Location{ID: id, SegmentID: id, LibraryID: lib, Key: "recordings/" + id + ".mkv", Size: 1, State: "verified"}
		b, _ = json.Marshal(loc)
		if _, e = tx.Exec("INSERT INTO locations(id,segment,library,key,data) VALUES(?,?,?,?,?)", id, id, lib, loc.Key, b); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	apiRows, e := s.store.segments("cam-1", "", time.Time{}, time.Time{})
	if e != nil || len(apiRows) != 10000 {
		t.Fatal("API bound failed", len(apiRows), e)
	}
	count := 0
	if e = s.store.walkSegments(context.Background(), "cam-1", "", time.Time{}, time.Time{}, func(Segment) error { count++; return nil }); e != nil || count != 10003 {
		t.Fatal("backup scan silently truncated", count, e)
	}
	rows, e := s.store.segments("cam-1", "subset", time.Time{}, time.Time{})
	if e != nil || len(rows) != 5002 {
		t.Fatal("library filter applied after limit", len(rows), e)
	}
}
func TestAuthorizationAlertIsSanitized(t *testing.T) {
	s := testServer(t)
	s.healthMu.Lock()
	id := stable("123:456") + "-1"
	s.health[id] = Health{ID: id}
	s.healthMu.Unlock()
	s.observeConnection("xiaomi://123:cn@relay?did=456&model=test.camera", errors.New("401 Unauthorized secret-never-store"))
	alerts, _ := readAll[Alert](s.store, "alerts")
	if len(alerts) != 1 || alerts[0].Rule != "auth" || strings.Contains(alerts[0].Message, "secret-never-store") {
		t.Fatal("authorization alert missing or unsafe", alerts)
	}
	s.observeConnection("xiaomi://123:cn@relay?did=456&model=test.camera", nil)
	alerts, _ = readAll[Alert](s.store, "alerts")
	if alerts[0].State != "recovered" {
		t.Fatal(alerts)
	}
}
func TestRetentionWaitsForFailedBackup(t *testing.T) {
	s := testServer(t)
	_, loc := fixture(t, s)
	target := addLocal(t, s, "backup")
	l, _ := s.library("local")
	l.RetentionDays = 1
	_ = s.store.put("libraries", l.ID, l)
	j := Job{ID: uid(), Kind: "copy", State: "failed", Source: l.ID, Target: target.ID}
	_ = s.store.put("jobs", j.ID, j)
	s.prune(context.Background(), l)
	if _, _, e := s.store.location(loc.ID); e != nil {
		t.Fatal("retention removed data required by failed backup", e)
	}
}
