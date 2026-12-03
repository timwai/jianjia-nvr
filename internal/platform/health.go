package platform

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Notification struct {
	ID      string    `json:"id"`
	AlertID string    `json:"alert_id"`
	Kind    string    `json:"kind"`
	Message string    `json:"message"`
	State   string    `json:"state"`
	Created time.Time `json:"created"`
}
type Gap struct {
	ID        string    `json:"id"`
	ChannelID string    `json:"channel_id"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Reason    string    `json:"reason"`
}
type BackupPolicy struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	ChannelID     string    `json:"channel_id"`
	Source        string    `json:"source"`
	Target        string    `json:"target"`
	IntervalHours int       `json:"interval_hours"`
	Enabled       bool      `json:"enabled"`
	LastRun       time.Time `json:"last_run"`
}

func (s *Server) setHealth(id string, fn func(*Health)) {
	s.healthMu.Lock()
	h := s.health[id]
	h.ID = id
	fn(&h)
	h.CheckedAt = time.Now().UTC()
	s.health[id] = h
	s.healthMu.Unlock()
}
func (s *Server) healthList() []Health {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	v := make([]Health, 0, len(s.health))
	for _, h := range s.health {
		v = append(v, h)
	}
	sort.Slice(v, func(i, j int) bool { return v[i].ID < v[j].ID })
	return v
}
func (s *Server) persistHealth(id string) {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if h, ok := s.health[id]; ok {
		_ = s.store.put("health", id, h)
	}
}
func quietAt(cfg Settings, now time.Time) bool {
	if cfg.QuietStart == "" || cfg.QuietEnd == "" || cfg.QuietStart == cfg.QuietEnd {
		return false
	}
	zone, e := time.LoadLocation(cfg.Timezone)
	if e != nil {
		zone = time.UTC
	}
	clock := now.In(zone).Format("15:04")
	if cfg.QuietStart < cfg.QuietEnd {
		return clock >= cfg.QuietStart && clock < cfg.QuietEnd
	}
	return clock >= cfg.QuietStart || clock < cfg.QuietEnd
}
func (s *Server) notify(a Alert, kind string) {
	cfg := s.settings()
	if kind == "recovery" && !cfg.RecoveryNotifications {
		return
	}
	now := time.Now().UTC()
	state := "ready"
	if quietAt(cfg, now) || a.SilencedUntil != nil && a.SilencedUntil.After(now) {
		state = "held"
	}
	id := stable(a.ID + kind + a.First.String())
	_ = s.store.put("notifications", id, Notification{ID: id, AlertID: a.ID, Kind: kind, Message: a.Message, State: state, Created: now})
}
func (s *Server) raise(rule, scope, message, severity string) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	id := stable(rule + ":" + scope)
	var a Alert
	_ = s.store.get("alerts", id, &a)
	now := time.Now().UTC()
	state := "active"
	if severity == "info" {
		state = "notice"
	}
	fresh := a.State != state
	if fresh {
		a = Alert{ID: id, Rule: rule, Scope: scope, First: now, Count: 0}
	}
	a.Last = now
	a.Count++
	a.State = state
	a.Message = message
	a.Severity = severity
	_ = s.store.put("alerts", id, a)
	if fresh {
		s.notify(a, "problem")
	}
}
func (s *Server) resolve(rule, scope string) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	id := stable(rule + ":" + scope)
	var a Alert
	if s.store.get("alerts", id, &a) != nil || a.State != "active" {
		return
	}
	now := time.Now().UTC()
	a.State = "recovered"
	a.RecoveredAt = &now
	a.Last = now
	_ = s.store.put("alerts", id, a)
	s.notify(a, "recovery")
}
func (s *Server) sampleDecode(ctx context.Context, seg Segment, loc Location, filename string) {
	var h Health
	s.healthMu.Lock()
	h = s.health[seg.ChannelID]
	s.healthMu.Unlock()
	if h.DecodeResult == "passed" && !h.LastDecode.IsZero() && time.Since(h.LastDecode) < time.Hour {
		return
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	decoded, e := exec.CommandContext(check, s.cfg.FFmpeg, "-hide_banner", "-loglevel", "error", "-xerror", "-nostdin", "-i", filename, "-map", "0:v:0", "-frames:v", "1", "-f", "framemd5", "-").Output()
	frames := 0
	for _, line := range strings.Split(string(decoded), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			frames++
		}
	}
	if e == nil && frames != 1 {
		e = errors.New("没有解码出视频帧")
	}
	result := "passed"
	if e != nil {
		result = "failed"
		s.raise("decode", seg.ChannelID, "录像文件抽样解码失败", "critical")
	} else {
		s.resolve("decode", seg.ChannelID)
	}
	s.setHealth(seg.ChannelID, func(h *Health) { h.LastDecode = time.Now().UTC(); h.DecodeResult = result })
}
func (s *Server) loop() {
	defer s.wg.Done()
	s.recoverPending()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	maintenance := time.NewTicker(time.Minute)
	defer maintenance.Stop()
	for {
		s.controlMu.RLock()
		s.reconcile()
		s.runJobs()
		s.inspectHealth()
		s.controlMu.RUnlock()
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		case <-s.jobWake:
		case <-maintenance.C:
			s.maintenance()
		}
	}
}
func (s *Server) reconcile() {
	policies, e := readAll[Policy](s.store, "policies")
	if e != nil {
		return
	}
	enabled := map[string]Policy{}
	for _, p := range policies {
		if !p.Enabled {
			s.resolve("policy_storage", p.ID)
		}
		if p.Enabled {
			if _, ok := s.channel(p.ID); ok {
				if l, e := s.library(p.LibraryID); e == nil && l.Writable {
					enabled[p.ID] = p
					s.resolve("policy_storage", p.ID)
				} else {
					s.setHealth(p.ID, func(h *Health) { h.State = "storage_unavailable"; h.Reason = "目标库不可写，录像已暂停" })
					s.raise("policy_storage", p.ID, "录像目标库不可写，录像已暂停", "warning")
				}
			}
		}
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	for id, cancel := range s.runs {
		if _, ok := enabled[id]; !ok {
			cancel()
		}
	}
	for id, p := range enabled {
		if _, ok := s.runs[id]; ok {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		s.runs[id] = cancel
		done := make(chan struct{})
		s.runDone[id] = done
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { s.runMu.Lock(); delete(s.runs, id); delete(s.runDone, id); close(done); s.runMu.Unlock() }()
			s.supervise(ctx, p)
		}()
	}
}
func (s *Server) inspectHealth() {
	defer func() {
		for _, current := range s.healthList() {
			s.persistHealth(current.ID)
		}
	}()
	policies, _ := readAll[Policy](s.store, "policies")
	enabled := map[string]bool{}
	for _, p := range policies {
		enabled[p.ID] = p.Enabled
	}
	for _, h := range s.healthList() {
		if !enabled[h.ID] {
			s.setHealth(h.ID, func(h *Health) { h.State = "idle"; h.Reason = "录像已暂停" })
			s.resolve("stalled", h.ID)
			s.resolve("seal", h.ID)
			continue
		}
		if h.State == "auth_required" || h.State == "storage_unavailable" || h.State == "unavailable" {
			s.resolve("stalled", h.ID)
			s.resolve("seal", h.ID)
			continue
		}
		lastProgress := h.LastMedia
		if h.SessionStart.After(lastProgress) {
			lastProgress = h.SessionStart
		}
		if !lastProgress.IsZero() && time.Since(lastProgress) > 15*time.Second {
			s.setHealth(h.ID, func(h *Health) { h.State = "stalled"; h.Reason = "超过 15 秒未收到媒体进展" })
			s.raise("stalled", h.ID, "录像媒体没有持续进展", "critical")
		} else if !h.LastMedia.IsZero() {
			s.resolve("stalled", h.ID)
			lastSeal := h.LastSegment
			if h.SessionStart.After(lastSeal) {
				lastSeal = h.SessionStart
			}
			if !lastSeal.IsZero() && time.Since(lastSeal) > time.Duration(2*s.cfg.SegmentSeconds+30)*time.Second {
				s.raise("seal", h.ID, "媒体仍在接收，但分片没有按时完成", "critical")
			} else {
				s.resolve("seal", h.ID)
			}
		}
	}
}
func (s *Server) maintenance() {
	// Only one periodic maintenance goroutine may mutate libraries at a time.
	s.jobsMu.Lock()
	if s.activeJobs["maintenance"] {
		s.jobsMu.Unlock()
		return
	}
	s.activeJobs["maintenance"] = true
	s.jobsMu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.controlMu.RLock()
		defer s.controlMu.RUnlock()
		defer func() { s.jobsMu.Lock(); delete(s.activeJobs, "maintenance"); s.jobsMu.Unlock() }()
		ctx, cancel := context.WithTimeout(s.ctx, 50*time.Second)
		defer cancel()
		libs, _ := readAll[Library](s.store, "libraries")
		for _, l := range libs {
			if ctx.Err() != nil {
				return
			}
			if l.State == "unchecked" || l.State == "needs_relink" {
				continue
			}
			if l.Writable {
				if q, d := s.libraryNeedsSpace(l, 1, 0); q || d {
					_ = s.ensureLibrarySpace(ctx, l, 1)
				}
			}
			checkErr := s.checkLibrary(ctx, l)
			state := "ready"
			if checkErr != nil {
				state = "unavailable"
			}
			var e error
			l, e = s.updateLibraryState(l, state)
			if e != nil {
				continue
			}
			if checkErr != nil {
				s.raise("storage", l.ID, checkErr.Error(), "critical")
			} else {
				s.resolve("storage", l.ID)
			}
			if l.State == "ready" && l.Writable {
				s.prune(ctx, l)
			}
		}
		s.scheduleBackups()
		s.releaseNotifications()
		s.retryIngest()
		s.pruneCache()
	}()
}
func (s *Server) retryIngest() {
	s.enqueuePending()
	jobs, _ := readAll[Job](s.store, "jobs")
	for _, j := range jobs {
		if j.Kind == "ingest" && j.State == "failed" && j.Attempt < 5 && time.Since(j.Updated) > time.Duration(j.Attempt)*time.Minute {
			j.State = "queued"
			_ = s.store.put("jobs", j.ID, j)
		}
	}
}
func (s *Server) scheduleBackups() {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	policies, _ := readAll[BackupPolicy](s.store, "backup_policies")
	jobs, _ := readAll[Job](s.store, "jobs")
	for _, p := range policies {
		if !p.Enabled || time.Since(p.LastRun) < time.Duration(p.IntervalHours)*time.Hour {
			continue
		}
		pending := false
		for _, j := range jobs {
			if j.Kind == "copy" && j.Source == p.Source && j.Target == p.Target && (j.State == "queued" || j.State == "running") {
				pending = true
			}
		}
		if pending {
			continue
		}
		if _, e := s.newJob(Job{Kind: "copy", Source: p.Source, Target: p.Target, ChannelID: p.ChannelID, End: time.Now().UTC()}); e == nil {
			p.LastRun = time.Now().UTC()
			_ = s.store.put("backup_policies", p.ID, p)
		}
	}
}
func (s *Server) releaseNotifications() {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	notes, _ := readAll[Notification](s.store, "notifications")
	now := time.Now().UTC()
	sort.Slice(notes, func(i, j int) bool { return notes[i].Created.After(notes[j].Created) })
	for i, n := range notes {
		if i >= 500 || now.Sub(n.Created) > 30*24*time.Hour {
			_, _ = s.store.db.Exec("DELETE FROM records WHERE kind='notifications' AND id=?", n.ID)
			continue
		}
		if n.State != "held" || quietAt(s.settings(), now) {
			continue
		}
		var a Alert
		_ = s.store.get("alerts", n.AlertID, &a)
		if a.SilencedUntil != nil && a.SilencedUntil.After(now) {
			continue
		}
		n.State = "ready"
		if n.Kind == "problem" && a.State == "recovered" {
			n.State = "superseded"
		}
		_ = s.store.put("notifications", n.ID, n)
	}
}
func (s *Server) prune(ctx context.Context, l Library) {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	current, e := s.library(l.ID)
	if e != nil || !current.Writable || current.State != "ready" || current.RetentionDays <= 0 {
		return
	}
	l = current
	cutoff := time.Now().UTC().Add(-time.Duration(l.RetentionDays) * 24 * time.Hour)
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	for id := range s.activeJobs {
		if id != "maintenance" {
			return
		}
	}
	segments, e := s.store.segments("", l.ID, time.Time{}, cutoff)
	if e != nil {
		return
	}
	jobs, _ := readAll[Job](s.store, "jobs")
	for _, seg := range segments {
		if seg.End.After(cutoff) {
			continue
		}
		protected := false
		for _, j := range jobs {
			if j.Kind == "copy" && j.State != "completed" && j.State != "cancelled" && (j.Source == "" || j.Source == l.ID) && (j.ChannelID == "" || j.ChannelID == seg.ChannelID) && (j.Start.IsZero() || seg.End.After(j.Start)) && (j.End.IsZero() || seg.Start.Before(j.End)) {
				protected = true
				break
			}
		}
		if protected {
			continue
		}
		for _, loc := range seg.Locations {
			if loc.LibraryID != l.ID {
				continue
			}
			if e = s.deleteObject(ctx, l, loc.Key); e != nil && !errors.Is(e, os.ErrNotExist) {
				s.raise("retention", l.ID, "旧录像清理失败", "warning")
				return
			}
			_ = s.deleteObject(ctx, l, loc.Key+".meta.json")
			_, _ = s.store.db.Exec("DELETE FROM locations WHERE id=?", loc.ID)
		}
	}
	_, _ = s.store.db.Exec("DELETE FROM segments WHERE NOT EXISTS (SELECT 1 FROM locations WHERE locations.segment=segments.id)")
}
func (s *Server) pruneCache() {
	if !s.artifactMu.TryLock() {
		return
	}
	defer s.artifactMu.Unlock()
	s.jobQueueMu.Lock()
	defer s.jobQueueMu.Unlock()
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	busy := false
	for id := range s.activeJobs {
		if id != "maintenance" {
			busy = true
		}
	}
	if busy {
		return
	}
	// Finalized source recordings live in libraries, never here. Keep export downloads for 24h.
	jobs, _ := readAll[Job](s.store, "jobs")
	for _, j := range jobs {
		if validateID(j.ID) == nil && (j.Kind == "replay" || j.Kind == "export") && (j.State == "failed" || j.State == "interrupted") {
			_ = os.RemoveAll(filepath.Join(s.cfg.DataDir, "exports", j.ID))
		}

		if j.State == "completed" && (j.Kind == "replay" || j.Kind == "export") && time.Since(j.Updated) > 24*time.Hour && within(filepath.Join(s.cfg.DataDir, "exports"), j.Artifact) {
			_ = os.RemoveAll(filepath.Dir(j.Artifact))
			j.State = "expired"
			j.Artifact = ""
			_ = s.store.put("jobs", j.ID, j)
		}
	}
	_ = filepath.WalkDir(filepath.Join(s.cfg.DataDir, "cache"), func(name string, d os.DirEntry, e error) error {
		if e == nil && !d.IsDir() {
			if i, e := d.Info(); e == nil && time.Since(i.ModTime()) > 24*time.Hour {
				_ = os.Remove(name)
			}
		}
		return nil
	})
}
