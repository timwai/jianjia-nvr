package platform

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if i := strings.Index(p, "/api/platform/"); i >= 0 {
		p = p[i+len("/api/platform/"):]
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if s.alertCleanupAPI(w, r, parts) {
		return
	}
	if len(parts) == 3 && parts[0] == "channels" && parts[2] == "privacy" {
		s.cameraPrivacyAPI(w, r, parts[1])
		return
	}
	if s.managementAPI(w, r, parts) {
		return
	}
	if len(parts) == 3 && parts[0] == "channels" && parts[2] == "connection" && r.Method == "GET" {
		c, ok := s.channel(parts[1])
		if !ok {
			bad(w, 404, "摄像头不存在")
			return
		}
		if !permitted(s.currentUser(r), c.ID) {
			bad(w, 403, "无权观看此摄像头")
			return
		}
		jsonResponse(w, map[string]any{"streams": connectionOrder(c)})
		return
	}
	if len(parts) == 3 && parts[0] == "channels" && (parts[2] == "controls" || parts[2] == "presets") {
		s.cameraControlAPI(w, r, parts[1], parts[2])
		return
	}
	if r.Method == "PUT" && len(parts) == 2 && parts[0] == "notifications" {
		s.alertMu.Lock()
		defer s.alertMu.Unlock()
		var n Notification
		if s.store.get("notifications", parts[1], &n) != nil {
			bad(w, 404, "通知不存在")
			return
		}
		n.State = "read"
		if e := s.store.put("notifications", n.ID, n); e != nil {
			bad(w, 500, "通知保存失败")
			return
		}
		jsonResponse(w, n)
		return
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		switch {
		case p == "state":
			if u := s.currentUser(r); u != nil && u.Role != "admin" {
				s.restrictedState(w, r, u)
				return
			}
			libs, e := readAll[Library](s.store, "libraries")
			if e != nil {
				bad(w, 500, "数据库读取失败")
				return
			}
			for i := range libs {
				libs[i].UsedBytes = s.libraryUsed(libs[i].ID)
				libs[i] = s.publicLibrary(libs[i])
			}
			policies, _ := readAll[Policy](s.store, "policies")
			s.alertMu.Lock()
			alerts, _ := readAll[Alert](s.store, "alerts")
			notes, _ := readAll[Notification](s.store, "notifications")
			s.alertMu.Unlock()
			jobs, _ := readAll[Job](s.store, "jobs")
			backups, _ := readAll[BackupPolicy](s.store, "backup_policies")
			marks, _ := readAll[Bookmark](s.store, "bookmarks")
			for i := range jobs {
				jobs[i] = s.publicJob(jobs[i])
			}
			channels := append([]Channel{}, s.channels...)
			for i := range channels {
				channels[i].Sources = nil
			}
			jsonResponse(w, map[string]any{"channels": channels, "libraries": libs, "policies": policies, "health": s.healthList(), "alerts": alerts, "jobs": jobs, "backup_policies": backups, "notifications": notes, "bookmarks": marks, "settings": s.settings(), "segment_seconds": s.cfg.SegmentSeconds, "cache_bytes": s.cfg.CacheBytes, "cache_used": s.cacheUsed()})
			return
		case p == "segments":
			from, to, e := queryRange(r)
			if e != nil {
				bad(w, 400, e.Error())
				return
			}
			segs, e := s.store.segments(r.URL.Query().Get("channel"), r.URL.Query().Get("library"), from, to)
			if e != nil {
				bad(w, 500, "录像索引读取失败")
				return
			}
			if u := s.currentUser(r); u != nil && u.Role != "admin" {
				visible := []Segment{}
				for _, seg := range segs {
					if permitted(u, seg.ChannelID) {
						visible = append(visible, seg)
					}
				}
				segs = visible
			}
			jsonResponse(w, map[string]any{"segments": segs, "truncated": len(segs) == 10000})
			return
		case len(parts) == 2 && parts[0] == "jobs":
			var j Job
			if s.store.get("jobs", parts[1], &j) != nil {
				bad(w, 404, "任务不存在")
				return
			}
			jsonResponse(w, s.publicJob(j))
			return
		case len(parts) == 4 && parts[0] == "jobs" && parts[2] == "hls":
			s.serveReplayHLS(w, r, parts[1], parts[3])
			return
		case len(parts) == 3 && parts[0] == "jobs" && parts[2] == "file":
			s.serveArtifact(w, r, parts[1])
			return
		case len(parts) == 3 && parts[0] == "media" && parts[2] == "original":
			_, loc, e := s.store.location(parts[1])
			if e != nil {
				bad(w, 404, "录像不存在")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
			defer cancel()
			name, e := s.materialize(ctx, loc)
			if e != nil {
				bad(w, 503, "录像暂时不可读取")
				return
			}
			dlName := path.Base(loc.Key)
			if dlName == "" || dlName == "." || dlName == "/" || strings.ContainsAny(dlName, "\"\\\r\n") {
				dlName = loc.SegmentID + ".mkv"
			}
			w.Header().Set("Content-Disposition", "attachment; filename="+dlName)
			http.ServeFile(w, r, name)
			return
		}
	}
	if r.Method == "POST" && p == "bookmarks" {
		var v Bookmark
		if body(r, &v) != nil || validateID(v.ChannelID) != nil || strings.TrimSpace(v.Title) == "" || len(v.Title) > 200 || !v.End.After(v.Start) {
			bad(w, 400, "标记的名称或时间范围无效")
			return
		}
		if !permitted(s.currentUser(r), v.ChannelID) {
			bad(w, 403, "无权标记该通道")
			return
		}
		v.ID = uid()
		if e := s.store.put("bookmarks", v.ID, v); e != nil {
			bad(w, 500, "标记保存失败")
			return
		}
		jsonResponse(w, v)
		return
	}
	if r.Method == "DELETE" && len(parts) == 2 && parts[0] == "bookmarks" {
		_, e := s.store.db.Exec("DELETE FROM records WHERE kind='bookmarks' AND id=?", parts[1])
		if e != nil {
			bad(w, 500, "标记删除失败")
			return
		}
		jsonResponse(w, map[string]bool{"ok": true})
		return
	}
	if r.Method == "POST" && p == "jobs" {
		var v struct {
			Kind         string    `json:"kind"`
			PlaybackMode string    `json:"playback_mode"`
			Source       string    `json:"source"`
			Target       string    `json:"target"`
			ChannelID    string    `json:"channel_id"`
			Start        time.Time `json:"start"`
			End          time.Time `json:"end"`
		}
		if body(r, &v) != nil {
			bad(w, 400, "任务参数无效")
			return
		}
		j := Job{Kind: v.Kind, PlaybackMode: v.PlaybackMode, Source: v.Source, Target: v.Target, ChannelID: v.ChannelID, Start: v.Start, End: v.End}
		if u := s.currentUser(r); u != nil {
			j.Owner = u.ID
			if u.Role != "admin" {
				if j.Kind == "replay" {
					seg, _, e := s.store.location(j.Source)
					if e != nil || !permitted(u, seg.ChannelID) {
						bad(w, 403, "无权回放该通道")
						return
					}
					j.ChannelID = seg.ChannelID
				} else if j.Kind != "export" || j.ChannelID == "" || !permitted(u, j.ChannelID) {
					bad(w, 403, "无权创建此任务")
					return
				}
			}
		}
		if e := s.validateJob(j); e != nil {
			bad(w, 400, e.Error())
			return
		}
		job, e := s.newJob(j)
		if e != nil {
			bad(w, 409, e.Error())
			return
		}
		jsonResponse(w, s.publicJob(job))
		return
	}
	if r.Method == "POST" && len(parts) == 3 && parts[0] == "jobs" && parts[2] == "retry" {
		s.jobQueueMu.Lock()
		defer s.jobQueueMu.Unlock()
		var j Job
		if s.store.get("jobs", parts[1], &j) != nil {
			bad(w, 404, "任务不存在")
			return
		}
		s.jobsMu.Lock()
		active := s.activeJobs[j.ID]
		s.jobsMu.Unlock()
		if active || (j.State != "failed" && j.State != "interrupted") {
			bad(w, 409, "此任务当前不能重试")
			return
		}
		j.State = "queued"
		j.Error = ""
		j.Updated = time.Now().UTC()
		if e := s.store.put("jobs", j.ID, j); e != nil {
			bad(w, 500, "任务保存失败")
			return
		}
		jsonResponse(w, j)
		return
	}
	if parts[0] == "libraries" {
		s.libraryAPI(w, r, parts)
		return
	}
	if r.Method == "PUT" && len(parts) == 3 && parts[0] == "channels" && parts[2] == "recording" {
		channel, ok := s.channel(parts[1])
		if !ok {
			bad(w, 404, "摄像头不存在")
			return
		}
		var p Policy
		if body(r, &p) != nil {
			bad(w, 400, "录像策略无效")
			return
		}
		p.ID = channel.ID
		if p.Stream == "" {
			p.Stream = "auto"
		}
		found := p.Stream == "auto"
		for _, stream := range channel.Alternatives {
			if stream == p.Stream {
				found = true
			}
		}
		if !found {
			bad(w, 400, "请选择摄像头的可用连接")
			return
		}
		l, e := s.library(p.LibraryID)
		if e != nil {
			bad(w, 400, "录像库不存在")
			return
		}
		if p.Enabled {
			ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
			e = s.checkLibrary(ctx, l)
			cancel()
			if e != nil || !l.Writable {
				bad(w, 409, "目标库不可写，请先检测或更换录像库")
				return
			}
		}
		if e = s.store.put("policies", p.ID, p); e != nil {
			bad(w, 500, "策略保存失败")
			return
		}
		s.runMu.Lock()
		if cancel := s.runs[p.ID]; cancel != nil {
			cancel()
		}
		s.runMu.Unlock()
		jsonResponse(w, p)
		return
	}
	if r.Method == "PUT" && p == "settings" {
		var v Settings
		if body(r, &v) != nil {
			bad(w, 400, "设置无效")
			return
		}
		if e := validateSettings(v); e != nil {
			bad(w, 400, e.Error())
			return
		}
		if _, e := s.library(v.DefaultLibrary); e != nil {
			bad(w, 400, "默认录像库不存在")
			return
		}
		v.ID = "main"
		if e := s.store.put("settings", "main", v); e != nil {
			bad(w, 500, "设置保存失败")
			return
		}
		jsonResponse(w, v)
		return
	}
	if r.Method == "PUT" && len(parts) == 2 && parts[0] == "alerts" {
		var v struct {
			Acknowledged   *bool `json:"acknowledged"`
			SilenceMinutes *int  `json:"silence_minutes"`
		}
		if body(r, &v) != nil || v.SilenceMinutes != nil && (*v.SilenceMinutes < 0 || *v.SilenceMinutes > 10080) {
			bad(w, 400, "告警操作参数无效")
			return
		}
		s.alertMu.Lock()
		defer s.alertMu.Unlock()
		var a Alert
		if s.store.get("alerts", parts[1], &a) != nil {
			bad(w, 404, "告警不存在")
			return
		}
		if v.Acknowledged != nil {
			a.Acknowledged = *v.Acknowledged
		}
		if v.SilenceMinutes != nil {
			a.SilencedUntil = nil
			if *v.SilenceMinutes > 0 {
				until := time.Now().UTC().Add(time.Duration(*v.SilenceMinutes) * time.Minute)
				a.SilencedUntil = &until
			}
		}
		if e := s.store.put("alerts", a.ID, a); e != nil {
			bad(w, 500, "告警保存失败")
			return
		}
		jsonResponse(w, a)
		return
	}
	if parts[0] == "backup-policies" {
		s.backupMu.Lock()
		defer s.backupMu.Unlock()
		if (r.Method == "POST" && len(parts) == 1) || (r.Method == "PUT" && len(parts) == 2) {
			var b BackupPolicy
			if body(r, &b) != nil {
				bad(w, 400, "备份策略无效")
				return
			}
			if len(parts) == 2 {
				b.ID = parts[1]
				var old BackupPolicy
				if s.store.get("backup_policies", b.ID, &old) != nil {
					bad(w, 404, "策略不存在")
					return
				}
				b.LastRun = old.LastRun
			} else {
				b.ID = uid()
				b.LastRun = time.Time{}
			}
			if strings.TrimSpace(b.Name) == "" || b.IntervalHours < 1 || b.IntervalHours > 168 || b.Source == b.Target {
				bad(w, 400, "名称、间隔或目标库无效")
				return
			}
			l, e := s.library(b.Target)
			if e != nil || !l.Writable {
				bad(w, 400, "目标库不可写")
				return
			}
			if b.Source != "" {
				if _, e = s.library(b.Source); e != nil {
					bad(w, 400, "来源库不存在")
					return
				}
			}
			if b.ChannelID != "" {
				if _, ok := s.channel(b.ChannelID); !ok {
					bad(w, 400, "摄像头不存在")
					return
				}
			}
			if e = s.store.put("backup_policies", b.ID, b); e != nil {
				bad(w, 500, "策略保存失败")
				return
			}
			jsonResponse(w, b)
			return
		}
		if r.Method == "DELETE" && len(parts) == 2 {
			_, e := s.store.db.Exec("DELETE FROM records WHERE kind='backup_policies' AND id=?", parts[1])
			if e != nil {
				bad(w, 500, "删除失败")
				return
			}
			jsonResponse(w, map[string]bool{"ok": true})
			return
		}
	}
	if r.Method == "POST" && p == "recovery/preview" {
		r.Body = http.MaxBytesReader(w, r.Body, 65<<20)
		if e := r.ParseMultipartForm(8 << 20); e != nil {
			bad(w, 400, "无法读取恢复文件，最大 64 MB")
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		f, _, e := r.FormFile("file")
		if e != nil {
			bad(w, 400, "请选择恢复包")
			return
		}
		defer f.Close()
		preview, e := s.stageRecovery(f)
		if e != nil {
			bad(w, 400, e.Error())
			return
		}
		jsonResponse(w, preview)
		return
	}
	if r.Method == "POST" && p == "recovery/apply" {
		var v struct {
			ID string `json:"id"`
		}
		if body(r, &v) != nil {
			bad(w, 400, "恢复预览无效")
			return
		}
		id, e := s.applyRecovery(v.ID)
		if e != nil {
			bad(w, 409, e.Error())
			return
		}
		jsonResponse(w, map[string]string{"rollback_id": id})
		return
	}
	bad(w, 404, "接口不存在")
}
func (s *Server) libraryAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method == "POST" && len(parts) == 3 && parts[2] == "check" {
		l, e := s.library(parts[1])
		if e != nil {
			bad(w, 404, "录像库不存在")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		if e = s.checkLibrary(ctx, l); e != nil {
			if _, changed := s.updateLibraryState(l, "unavailable"); changed != nil {
				bad(w, 409, changed.Error())
				return
			}
			s.raise("storage", l.ID, e.Error(), "critical")
			bad(w, 409, e.Error())
			return
		}
		if _, e = s.updateLibraryState(l, "ready"); e != nil {
			bad(w, 409, e.Error())
			return
		}
		s.resolve("storage", l.ID)
		jsonResponse(w, map[string]string{"state": "ready"})
		return
	}
	if (r.Method == "POST" && len(parts) == 1) || (r.Method == "PUT" && len(parts) == 2) {
		var input libraryInput
		if body(r, &input) != nil {
			bad(w, 400, "录像库配置无效")
			return
		}
		l := input.Library
		s.mutationMu.Lock()
		defer s.mutationMu.Unlock()
		if len(parts) == 2 {
			old, e := s.library(parts[1])
			if e != nil {
				bad(w, 404, "录像库不存在")
				return
			}
			l.ID = old.ID
			l.Identity = old.Identity
			if old.Type == l.Type && l.CredentialRef == "" {
				l.CredentialRef = old.CredentialRef
			}
			moved := old.Type != l.Type || old.Path != l.Path || old.Endpoint != l.Endpoint || old.Bucket != l.Bucket || old.Prefix != l.Prefix || old.Share != l.Share || old.Domain != l.Domain || (old.Type == "webdav" || old.Type == "smb") && old.Username != "" && old.Username != l.Username
			if moved {
				policies, _ := readAll[Policy](s.store, "policies")
				for _, p := range policies {
					if p.LibraryID == old.ID && p.Enabled {
						bad(w, 409, "请先暂停录像，再更换空库地址")
						return
					}
				}
				jobs, _ := readAll[Job](s.store, "jobs")
				for _, j := range jobs {
					if (j.State == "queued" || j.State == "running") && (j.Target == old.ID || j.Source == old.ID) {
						bad(w, 409, "库仍有未完成任务，请完成后再更换地址")
						return
					}
				}
			}
			if s.libraryUsed(old.ID) > 0 && old.State != "needs_relink" && moved {
				bad(w, 409, "含录像的库不能直接更换地址，请新建库并备份录像")
				return
			}
		} else {
			l.ID = uid()
			l.Identity = ""
		}
		credential, e := s.prepareStorageCredential(&l, input)
		if e != nil {
			bad(w, 400, e.Error())
			return
		}
		if e := s.validateLibrary(&l); e != nil {
			bad(w, 400, e.Error())
			return
		}
		l.UsedBytes = 0
		if e := s.storeLibrary(l, credential); e != nil {
			bad(w, 500, "录像库保存失败")
			return
		}
		jsonResponse(w, s.publicLibrary(l))
		return
	}
	if r.Method == "DELETE" && len(parts) == 2 {
		id := parts[1]
		s.mutationMu.Lock()
		defer s.mutationMu.Unlock()
		if id == s.settings().DefaultLibrary || s.libraryUsed(id) > 0 {
			bad(w, 409, "默认库或仍有录像的库不能删除")
			return
		}
		policies, _ := readAll[Policy](s.store, "policies")
		for _, p := range policies {
			if p.LibraryID == id {
				bad(w, 409, "请先移除关联的录像策略")
				return
			}
		}
		backups, _ := readAll[BackupPolicy](s.store, "backup_policies")
		for _, p := range backups {
			if p.Source == id || p.Target == id {
				bad(w, 409, "请先移除关联的备份策略")
				return
			}
		}
		jobs, _ := readAll[Job](s.store, "jobs")
		for _, j := range jobs {
			if (j.Source == id || j.Target == id) && (j.State == "queued" || j.State == "running") {
				bad(w, 409, "此库仍有未完成任务")
				return
			}
		}
		if _, e := s.store.db.Exec("DELETE FROM records WHERE kind='libraries' AND id=?", id); e != nil {
			bad(w, 500, "录像库删除失败")
			return
		}
		s.storageMu.Lock()
		if entry, ok := s.s3Clients[id]; ok {
			entry.transport.CloseIdleConnections()
			delete(s.s3Clients, id)
		}
		if entry, ok := s.webdavClients[id]; ok {
			entry.client.transport.CloseIdleConnections()
			entry.client.readClient.CloseIdleConnections()
			delete(s.webdavClients, id)
		}
		s.storageMu.Unlock()
		_ = os.Remove(s.storageCredentialPath(id))
		jsonResponse(w, map[string]bool{"ok": true})
		return
	}
	bad(w, 404, "接口不存在")
}
func (s *Server) validateJob(j Job) error {
	switch j.Kind {
	case "snapshot":
		if j.Target != "" {
			l, e := s.library(j.Target)
			if e != nil || !l.Writable {
				return errors.New("备份目标库不可写")
			}
		}
	case "reindex":
		if _, e := s.library(j.Target); e != nil {
			return errors.New("录像库不存在")
		}
	case "copy":
		target, e := s.library(j.Target)
		if e != nil || !target.Writable {
			return errors.New("目标录像库不可写")
		}
		if j.Source == j.Target {
			return errors.New("来源库和目标库不能相同")
		}
		if j.Source != "" {
			if _, e = s.library(j.Source); e != nil {
				return errors.New("来源库不存在")
			}
		}
	case "replay":
		if j.PlaybackMode != "" && j.PlaybackMode != "native" && j.PlaybackMode != "compatible" && j.PlaybackMode != "stream" {
			return errors.New("回放模式无效")
		}
		if _, _, e := s.store.location(j.Source); e != nil {
			return errors.New("录像分片不存在")
		}
	case "export":
		if j.ChannelID == "" || j.Start.IsZero() || j.End.IsZero() || !j.End.After(j.Start) || j.End.Sub(j.Start) > 12*time.Hour {
			return errors.New("导出范围需在 12 小时以内")
		}
	default:
		return errors.New("不支持的任务类型")
	}
	if j.ChannelID != "" {
		if validateID(j.ChannelID) != nil {
			return errors.New("摄像头标识无效")
		}
	}
	return nil
}
func queryRange(r *http.Request) (time.Time, time.Time, error) {
	var from, to time.Time
	var e error
	if v := r.URL.Query().Get("from"); v != "" {
		from, e = time.Parse(time.RFC3339Nano, v)
		if e != nil {
			return from, to, errors.New("开始时间无效")
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		to, e = time.Parse(time.RFC3339Nano, v)
		if e != nil {
			return from, to, errors.New("结束时间无效")
		}
	}
	if !to.IsZero() && !from.IsZero() && !to.After(from) {
		return from, to, errors.New("时间范围无效")
	}
	return from, to, nil
}
func validateSettings(v Settings) error {
	if _, e := time.LoadLocation(v.Timezone); e != nil {
		return errors.New("时区无效")
	}
	for _, clock := range []string{v.QuietStart, v.QuietEnd} {
		if clock != "" {
			t, e := time.Parse("15:04", clock)
			if e != nil || t.Format("15:04") != clock {
				return errors.New("静默时段需使用 HH:MM 格式")
			}
		}
	}
	if (v.QuietStart == "") != (v.QuietEnd == "") {
		return errors.New("请同时填写静默开始和结束时间")
	}
	return nil
}
