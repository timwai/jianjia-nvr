package platform

import "net/http"

func (s *Server) restrictedState(w http.ResponseWriter, r *http.Request, u *localUser) {
	channels := []Channel{}
	health := []Health{}
	policies := []Policy{}
	jobs := []Job{}
	marks := []Bookmark{}
	libraries := []Library{}
	for _, c := range s.channels {
		if permitted(u, c.ID) {
			c.Sources = nil
			channels = append(channels, c)
		}
	}
	for _, h := range s.healthList() {
		if permitted(u, h.ID) {
			health = append(health, h)
		}
	}
	if u.Role == "member" {
		all, _ := readAll[Policy](s.store, "policies")
		for _, p := range all {
			if permitted(u, p.ID) {
				policies = append(policies, p)
			}
		}
		allJobs, _ := readAll[Job](s.store, "jobs")
		for _, j := range allJobs {
			if j.Owner == u.ID && permitted(u, j.ChannelID) {
				j.Artifact = ""
				jobs = append(jobs, j)
			}
		}
		allMarks, _ := readAll[Bookmark](s.store, "bookmarks")
		for _, b := range allMarks {
			if permitted(u, b.ChannelID) {
				marks = append(marks, b)
			}
		}
		libs, _ := readAll[Library](s.store, "libraries")
		for _, l := range libs {
			libraries = append(libraries, Library{ID: l.ID, Name: l.Name, Type: l.Type, State: l.State})
		}
	}
	jsonResponse(w, map[string]any{"channels": channels, "health": health, "policies": policies, "jobs": jobs, "bookmarks": marks, "libraries": libraries, "settings": map[string]any{}, "alerts": []Alert{}, "notifications": []Notification{}, "backup_policies": []BackupPolicy{}, "segment_seconds": s.cfg.SegmentSeconds, "cache_bytes": 0, "cache_used": 0})
}
