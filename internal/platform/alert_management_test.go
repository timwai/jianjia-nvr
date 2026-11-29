package platform

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAlertCleanupRecoveredKeepsActiveAndNotice(t *testing.T) {
	s := testServer(t)
	s.raise("stream", "cam-1", "已恢复的断流", "critical")
	s.resolve("stream", "cam-1")
	s.raise("storage", "local", "存储不足", "critical")
	s.raise("migration", "main", "迁移提示", "info")
	recovered := stable("stream:cam-1")
	if err := s.store.put("notifications", "held", Notification{ID: "held", AlertID: recovered, State: "held", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	w := managementRequest(s, "DELETE", "alerts?state=recovered", "")
	var result struct {
		Deleted int `json:"deleted"`
		Notes   int `json:"notifications_deleted"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Deleted != 1 || result.Notes != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	alerts, _ := readAll[Alert](s.store, "alerts")
	notes, _ := readAll[Notification](s.store, "notifications")
	if len(alerts) != 2 || len(notes) != 2 {
		t.Fatal("unrelated records changed", alerts, notes)
	}
	for _, a := range alerts {
		if a.ID == recovered || a.State != "active" && a.State != "notice" {
			t.Fatal("active or notice state changed", a)
		}
	}
	for _, n := range notes {
		if n.AlertID == recovered {
			t.Fatal("associated notification retained", n)
		}
	}
}

func TestAlertCleanupSingleAndRepeatedDetection(t *testing.T) {
	s := testServer(t)
	s.raise("stream", "cam-1", "断流", "critical")
	s.raise("storage", "local", "存储不足", "critical")
	s.setHealth("cam-1", func(h *Health) { h.State = "stalled" })
	id := stable("stream:cam-1")
	w := managementRequest(s, "DELETE", "alerts/"+id, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if s.healthList()[0].State != "stalled" {
		t.Fatal("clearing an alert changed actual health")
	}
	if w = managementRequest(s, "PUT", "alerts/"+id, `{"acknowledged":true}`); w.Code != 404 {
		t.Fatal("deleted alert updated", w.Code)
	}
	s.releaseNotifications()
	notes, _ := readAll[Notification](s.store, "notifications")
	if len(notes) != 1 || notes[0].AlertID == id {
		t.Fatal("deleted notification was resurrected", notes)
	}
	s.raise("stream", "cam-1", "断流", "critical")
	var a Alert
	if s.store.get("alerts", id, &a) != nil || a.Count != 1 || a.State != "active" || a.Acknowledged {
		t.Fatal("detection failed after clearing", a)
	}
	s.resolve("stream", "cam-1")
	a = Alert{}
	if s.store.get("alerts", id, &a) != nil || a.State != "recovered" {
		t.Fatal("recovery failed after clearing", a)
	}
}

func TestNotificationCleanupAndClearAllIncludesOrphans(t *testing.T) {
	s := testServer(t)
	s.raise("stream", "cam-1", "断流", "critical")
	w := managementRequest(s, "DELETE", "notifications", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"notifications_deleted":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	alerts, _ := readAll[Alert](s.store, "alerts")
	if len(alerts) != 1 || alerts[0].State != "active" {
		t.Fatal("clearing notifications changed the alert", alerts)
	}
	s.resolve("stream", "cam-1")
	if err := s.store.put("notifications", "orphan", Notification{ID: "orphan", AlertID: "missing", State: "read"}); err != nil {
		t.Fatal(err)
	}
	w = managementRequest(s, "DELETE", "alerts", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"notifications_deleted":2`) {
		t.Fatal(w.Code, w.Body.String())
	}
	alerts, _ = readAll[Alert](s.store, "alerts")
	notes, _ := readAll[Notification](s.store, "notifications")
	if len(alerts) != 0 || len(notes) != 0 {
		t.Fatal("clear all left records behind", alerts, notes)
	}
	for _, path := range []string{"alerts", "alerts?state=recovered", "notifications"} {
		w = managementRequest(s, "DELETE", path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"deleted":0`) || !strings.Contains(w.Body.String(), `"notifications_deleted":0`) {
			t.Fatal("empty cleanup not idempotent", path, w.Code, w.Body.String())
		}
	}
}

func TestAlertCleanupRollbackAndInvalidFilter(t *testing.T) {
	s := testServer(t)
	s.raise("stream", "cam-1", "断流", "critical")
	for _, path := range []string{"alerts?state=unknown", "alerts/" + stable("stream:cam-1") + "?state=recovered", "notifications?state=recovered"} {
		w := managementRequest(s, "DELETE", path, "")
		if w.Code != 400 {
			t.Fatal("invalid filter accepted", path, w.Code)
		}
	}
	if _, err := s.store.db.Exec("CREATE TRIGGER prevent_notification_delete BEFORE DELETE ON records WHEN OLD.kind='notifications' BEGIN SELECT RAISE(ABORT, 'test failure'); END"); err != nil {
		t.Fatal(err)
	}
	w := managementRequest(s, "DELETE", "alerts", "")
	if w.Code != 500 {
		t.Fatal(w.Code, w.Body.String())
	}
	alerts, _ := readAll[Alert](s.store, "alerts")
	notes, _ := readAll[Notification](s.store, "notifications")
	if len(alerts) != 1 || len(notes) != 1 {
		t.Fatal("partial cleanup was committed", alerts, notes)
	}
}

func TestAlertCleanupRequiresAdminAndSameOrigin(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	addIdentity(t, s, admin, "alert-member", "member", []string{"cam-1"})
	member := loginIdentity(t, s, "alert-member")
	s.raise("stream", "cam-1", "断流", "critical")
	for _, path := range []string{"alerts", "alerts?state=recovered", "alerts/" + stable("stream:cam-1"), "notifications"} {
		if w, _ := identityRequest(t, s, nil, "DELETE", path, nil); w.Code != 401 {
			t.Fatal("unauthenticated cleanup allowed", path, w.Code)
		}
		if w, _ := identityRequest(t, s, member, "DELETE", path, nil); w.Code != 403 {
			t.Fatal("member cleanup allowed", path, w.Code)
		}
	}
	r := httptest.NewRequest("DELETE", "http://localhost/api/platform/alerts", nil)
	r.AddCookie(admin)
	r.Header.Set("Origin", "https://other.example")
	w := httptest.NewRecorder()
	s.serve(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin cleanup allowed", w.Code)
	}
	if w, _ = identityRequest(t, s, admin, "DELETE", "alerts", nil); w.Code != 200 {
		t.Fatal("admin cleanup denied", w.Code, w.Body.String())
	}
}

func TestAlertCleanupConcurrentDetectionAndNotificationRelease(t *testing.T) {
	s := testServer(t)
	var wg sync.WaitGroup
	for _, action := range []func(){
		func() { s.raise("stream", "cam-1", "断流", "critical") },
		func() { s.resolve("stream", "cam-1") },
		s.releaseNotifications,
		func() {
			if w := managementRequest(s, "DELETE", "alerts", ""); w.Code != 200 {
				t.Error(w.Code, w.Body.String())
			}
		},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				action()
			}
		}()
	}
	wg.Wait()
	managementRequest(s, "DELETE", "alerts", "")
	s.releaseNotifications()
	alerts, _ := readAll[Alert](s.store, "alerts")
	notes, _ := readAll[Notification](s.store, "notifications")
	if len(alerts) != 0 || len(notes) != 0 {
		t.Fatal("cleared records reappeared without detection", alerts, notes)
	}
}
