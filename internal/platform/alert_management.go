package platform

import "net/http"

// Alert and notification mutations share alertMu with detection and notification
// release, so clearing a record cannot be undone by an in-flight update.
func (s *Server) alertCleanupAPI(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if r.Method != "DELETE" || len(parts) > 2 || (parts[0] != "alerts" && parts[0] != "notifications") {
		return false
	}
	state := r.URL.Query().Get("state")
	if state != "" && (parts[0] != "alerts" || len(parts) != 1 || state != "recovered") || parts[0] == "notifications" && len(parts) != 1 {
		bad(w, 400, "告警清理参数无效")
		return true
	}
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	selected := map[string]bool{}
	if parts[0] == "alerts" {
		alerts, err := readAll[Alert](s.store, "alerts")
		if err != nil {
			bad(w, 500, "告警记录读取失败")
			return true
		}
		for _, a := range alerts {
			if (len(parts) == 1 || a.ID == parts[1]) && (state == "" || a.State == state) {
				selected[a.ID] = true
			}
		}
		if len(parts) == 2 && len(selected) == 0 {
			bad(w, 404, "告警不存在")
			return true
		}
	}
	notes, err := readAll[Notification](s.store, "notifications")
	if err != nil {
		bad(w, 500, "通知记录读取失败")
		return true
	}
	tx, err := s.store.db.Begin()
	if err != nil {
		bad(w, 500, "告警记录清理失败")
		return true
	}
	defer tx.Rollback()
	for id := range selected {
		if _, err = tx.Exec("DELETE FROM records WHERE kind='alerts' AND id=?", id); err != nil {
			bad(w, 500, "告警记录清理失败")
			return true
		}
	}
	deletedNotes := 0
	clearAllNotes := parts[0] == "notifications" || len(parts) == 1 && state == ""
	for _, n := range notes {
		if !clearAllNotes && !selected[n.AlertID] {
			continue
		}
		if _, err = tx.Exec("DELETE FROM records WHERE kind='notifications' AND id=?", n.ID); err != nil {
			bad(w, 500, "通知记录清理失败")
			return true
		}
		deletedNotes++
	}
	if tx.Commit() != nil {
		bad(w, 500, "告警记录清理失败")
		return true
	}
	jsonResponse(w, map[string]int{"deleted": len(selected), "notifications_deleted": deletedNotes})
	return true
}
