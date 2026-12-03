package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func terminalJob(state string) bool {
	return state == "completed" || state == "failed" || state == "interrupted" || state == "cancelled" || state == "expired"
}

func (s *Server) managementAPI(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if parts[0] == "cache" {
		s.cacheAPI(w, r, parts)
		return true
	}
	if parts[0] == "devices" {
		s.deviceAPI(w, r, parts)
		return true
	}
	if len(parts) == 3 && parts[0] == "libraries" && parts[2] == "files" {
		s.libraryFilesAPI(w, r, parts[1])
		return true
	}
	if parts[0] != "jobs" {
		return false
	}
	if len(parts) == 3 && parts[2] == "stop" && r.Method == "POST" {
		s.jobQueueMu.Lock()
		var j Job
		if s.store.get("jobs", parts[1], &j) != nil {
			s.jobQueueMu.Unlock()
			bad(w, 404, "任务不存在")
			return true
		}
		if j.Kind == "ingest" || terminalJob(j.State) {
			s.jobQueueMu.Unlock()
			bad(w, 409, "此任务不能停止；分片归档需要保留到安全写入完成")
			return true
		}
		j.State, j.Error, j.Updated = "cancelled", "已由用户停止，已完成的副本保留", time.Now().UTC()
		if err := s.store.put("jobs", j.ID, j); err != nil {
			s.jobQueueMu.Unlock()
			bad(w, 500, "任务停止失败")
			return true
		}
		s.jobsMu.Lock()
		if cancel := s.jobCancels[j.ID]; cancel != nil {
			cancel()
		}
		s.jobsMu.Unlock()
		s.jobQueueMu.Unlock()
		jsonResponse(w, s.publicJob(j))
		return true
	}
	if r.Method != "DELETE" || len(parts) > 2 {
		return false
	}
	s.jobQueueMu.Lock()
	defer s.jobQueueMu.Unlock()
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	jobs, err := readAll[Job](s.store, "jobs")
	if err != nil {
		bad(w, 500, "任务记录读取失败")
		return true
	}
	deleted, skipped := 0, 0
	tx, err := s.store.db.Begin()
	if err != nil {
		bad(w, 500, "任务记录清除失败")
		return true
	}
	defer tx.Rollback()
	for _, j := range jobs {
		if len(parts) == 2 && j.ID != parts[1] || r.URL.Query().Get("kind") != "" && j.Kind != r.URL.Query().Get("kind") || r.URL.Query().Get("state") != "" && j.State != r.URL.Query().Get("state") {
			continue
		}
		if !terminalJob(j.State) || s.activeJobs[j.ID] || j.Kind == "ingest" && j.State != "completed" {
			if len(parts) == 2 {
				bad(w, 409, "请先停止任务并等待退出；未归档分片记录不能清除")
				return true
			}
			skipped++
			continue
		}
		if _, err = tx.Exec("DELETE FROM records WHERE kind='jobs' AND id=?", j.ID); err != nil {
			bad(w, 500, "任务记录清除失败")
			return true
		}
		deleted++
	}
	if tx.Commit() != nil {
		bad(w, 500, "任务记录清除失败")
		return true
	}
	jsonResponse(w, map[string]int{"deleted": deleted, "skipped": skipped})
	return true
}

type cacheGroup struct {
	ID        string `json:"id"`
	Bytes     int64  `json:"bytes"`
	Files     int    `json:"files"`
	Protected bool   `json:"protected"`
}

func directoryUsage(name string) (size int64, files int) {
	_ = filepath.WalkDir(name, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
				files++
			}
		}
		return nil
	})
	return
}

func (s *Server) cacheAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 1 && r.Method == "GET" {
		jobs, _ := readAll[Job](s.store, "jobs")
		kinds := map[string]string{}
		for _, j := range jobs {
			kinds[j.ID] = j.Kind
		}
		groups := []cacheGroup{}
		for _, id := range []string{"cache", "replay", "export", "recovery", "stage"} {
			g := cacheGroup{ID: id, Protected: id == "stage"}
			if id == "replay" || id == "export" {
				entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "exports"))
				for _, entry := range entries {
					kind := kinds[entry.Name()]
					if kind != "replay" {
						kind = "export"
					}
					if kind == id {
						n, f := directoryUsage(filepath.Join(s.cfg.DataDir, "exports", entry.Name()))
						g.Bytes += n
						g.Files += f
					}
				}
			} else {
				g.Bytes, g.Files = directoryUsage(filepath.Join(s.cfg.DataDir, id))
			}
			groups = append(groups, g)
		}
		jsonResponse(w, groups)
		return
	}
	if len(parts) != 2 || r.Method != "DELETE" {
		bad(w, 405, "请选择需要清除的缓存")
		return
	}
	group := parts[1]
	if group != "all" && group != "cache" && group != "replay" && group != "export" && group != "recovery" {
		bad(w, 400, "此缓存不可清除，录像中与待归档的源文件会自动保留")
		return
	}
	if !s.artifactMu.TryLock() {
		bad(w, 409, "有回放、下载或任务正在使用缓存，请停止后重试")
		return
	}
	defer s.artifactMu.Unlock()
	s.jobQueueMu.Lock()
	defer s.jobQueueMu.Unlock()
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	for id := range s.activeJobs {
		if id != "maintenance" {
			var job Job
			if s.store.get("jobs", id, &job) == nil && job.Kind == "ingest" {
				continue
			}
			bad(w, 409, "有任务正在使用缓存，请等待完成或停止任务")
			return
		}
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	jobs, _ := readAll[Job](s.store, "jobs")
	var freed int64
	remove := func(path string) error {
		n, _ := directoryUsage(path)
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		freed += n
		return nil
	}
	for _, j := range jobs {
		if !terminalJob(j.State) {
			continue
		}
		if (group == "all" || group == j.Kind) && (j.Kind == "replay" || j.Kind == "export") {
			if err := remove(filepath.Join(s.cfg.DataDir, "exports", j.ID)); err != nil {
				bad(w, 500, "回放或导出缓存清除失败")
				return
			}
			j.Artifact = ""
			if j.State == "completed" {
				j.State = "expired"
			}
			_ = s.store.put("jobs", j.ID, j)
		}
		if (group == "all" || group == "recovery") && j.Kind == "snapshot" && terminalJob(j.State) {
			j.Artifact = ""
			if j.State == "completed" {
				j.State = "expired"
			}
			_ = s.store.put("jobs", j.ID, j)
		}
	}
	// Records can be cleared separately from their generated files. Include
	// orphaned export directories so clearing history never strands disk usage.
	if group == "all" || group == "export" || group == "replay" {
		kinds := map[string]string{}
		for _, j := range jobs {
			kinds[j.ID] = j.Kind
		}
		entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "exports"))
		for _, entry := range entries {
			kind := kinds[entry.Name()]
			if kind != "replay" {
				kind = "export"
			}
			if group == "all" || group == kind {
				if err := remove(filepath.Join(s.cfg.DataDir, "exports", entry.Name())); err != nil {
					bad(w, 500, "临时文件清除失败")
					return
				}
			}
		}
	}
	for _, id := range []string{"cache", "recovery"} {
		if group == "all" || group == id {
			if err := remove(filepath.Join(s.cfg.DataDir, id)); err != nil {
				bad(w, 500, "缓存清除失败")
				return
			}
		}
	}
	jsonResponse(w, map[string]int64{"freed_bytes": freed})
}

func (s *Server) libraryFilesAPI(w http.ResponseWriter, r *http.Request, id string) {
	l, err := s.library(id)
	if err != nil {
		bad(w, 404, "录像库不存在")
		return
	}
	if r.Method == "GET" {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if offset < 0 {
			offset = 0
		}
		from, to, err := queryRange(r)
		if err != nil {
			bad(w, 400, err.Error())
			return
		}
		where := "l.library=?"
		args := []any{id}
		if ch := r.URL.Query().Get("channel"); ch != "" {
			where += " AND s.channel=?"
			args = append(args, ch)
		}
		if !from.IsZero() {
			where += " AND s.end>?"
			args = append(args, from.UTC().Format(indexTimeFormat))
		}
		if !to.IsZero() {
			where += " AND s.start<?"
			args = append(args, to.UTC().Format(indexTimeFormat))
		}
		var total int
		var totalBytes int64
		if err = s.store.db.QueryRow("SELECT COUNT(*),COALESCE(SUM(json_extract(l.data,'$.size')),0) FROM locations l JOIN segments s ON s.id=l.segment WHERE "+where, args...).Scan(&total, &totalBytes); err != nil {
			bad(w, 500, "文件列表读取失败")
			return
		}
		args = append(args, 100, offset)
		rows, err := s.store.db.Query("SELECT l.data,s.data,(SELECT COUNT(*) FROM locations c WHERE c.segment=l.segment) FROM locations l JOIN segments s ON s.id=l.segment WHERE "+where+" ORDER BY s.start DESC,l.id LIMIT ? OFFSET ?", args...)
		if err != nil {
			bad(w, 500, "文件列表读取失败")
			return
		}
		defer rows.Close()
		files := []map[string]any{}
		for rows.Next() {
			var raw, segment []byte
			var loc Location
			var seg Segment
			var copies int
			if err = rows.Scan(&raw, &segment, &copies); err != nil {
				break
			}
			if json.Unmarshal(raw, &loc) != nil || json.Unmarshal(segment, &seg) != nil {
				err = errors.New("invalid index")
				break
			}
			files = append(files, map[string]any{"id": loc.ID, "key": loc.Key, "size": loc.Size, "channel_id": seg.ChannelID, "start": seg.Start, "end": seg.End, "codec": seg.Codec, "copies": copies})
		}
		if err != nil || rows.Err() != nil {
			bad(w, 500, "文件索引读取失败")
			return
		}
		jsonResponse(w, map[string]any{"files": files, "total": total, "total_bytes": totalBytes, "offset": offset, "limit": 100})
		return
	}
	if r.Method != "DELETE" {
		bad(w, 405, "此接口不支持该操作")
		return
	}
	var v struct {
		IDs     []string  `json:"ids"`
		Channel string    `json:"channel"`
		From    time.Time `json:"from"`
		To      time.Time `json:"to"`
	}
	if body(r, &v) != nil {
		bad(w, 400, "清理参数无效")
		return
	}
	rangeMode := len(v.IDs) == 0 && (!v.From.IsZero() || !v.To.IsZero())
	if len(v.IDs) > 0 && (!v.From.IsZero() || !v.To.IsZero() || v.Channel != "") {
		bad(w, 400, "请勿同时指定文件列表与时间范围")
		return
	}
	if rangeMode {
		if v.From.IsZero() || v.To.IsZero() || !v.To.After(v.From) {
			bad(w, 400, "请选择有效的清理起止时间")
			return
		}
		if v.Channel != "" && validateID(v.Channel) != nil {
			bad(w, 400, "摄像头标识无效")
			return
		}
	} else if len(v.IDs) == 0 || len(v.IDs) > 200 {
		bad(w, 400, "每次请选择 1～200 个文件，或指定时间范围清理")
		return
	}
	if !l.Writable {
		bad(w, 409, "只读录像库不能删除文件")
		return
	}
	s.jobQueueMu.Lock()
	defer s.jobQueueMu.Unlock()
	jobs, _ := readAll[Job](s.store, "jobs")
	for _, j := range jobs {
		if !terminalJob(j.State) && j.Kind != "ingest" {
			bad(w, 409, "请先停止正在使用录像的任务后再删除文件")
			return
		}
	}
	if !s.artifactMu.TryLock() {
		bad(w, 409, "录像正在回放或下载，请关闭后重试")
		return
	}
	defer s.artifactMu.Unlock()
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	l, err = s.library(id)
	if err != nil {
		bad(w, 404, "录像库不存在")
		return
	}
	if !l.Writable {
		bad(w, 409, "只读录像库不能删除文件")
		return
	}
	locations := []Location{}
	timeout := 2 * time.Minute
	if rangeMode {
		timeout = 10 * time.Minute
		where := "l.library=? AND s.end>? AND s.start<?"
		args := []any{id, v.From.UTC().Format(indexTimeFormat), v.To.UTC().Format(indexTimeFormat)}
		if v.Channel != "" {
			where += " AND s.channel=?"
			args = append(args, v.Channel)
		}
		rows, qErr := s.store.db.Query("SELECT l.data FROM locations l JOIN segments s ON s.id=l.segment WHERE "+where+" ORDER BY s.start ASC,l.id ASC", args...)
		if qErr != nil {
			bad(w, 500, "文件列表读取失败")
			return
		}
		for rows.Next() {
			var raw []byte
			var loc Location
			if qErr = rows.Scan(&raw); qErr != nil {
				break
			}
			if json.Unmarshal(raw, &loc) != nil || !safeKey(loc.Key) {
				qErr = errors.New("invalid index")
				break
			}
			locations = append(locations, loc)
		}
		if qErr == nil {
			qErr = rows.Err()
		}
		rows.Close()
		if qErr != nil {
			bad(w, 500, "文件索引读取失败")
			return
		}
		if len(locations) == 0 {
			jsonResponse(w, map[string]any{"deleted": []string{}, "deleted_count": 0, "freed_bytes": int64(0), "failed": []string{}, "message": "所选时间范围内没有录像文件"})
			return
		}
	} else {
		seen := map[string]bool{}
		for _, fid := range v.IDs {
			if seen[fid] {
				continue
			}
			seen[fid] = true
			seg, loc, err := s.store.location(fid)
			if err != nil || loc.LibraryID != id || !safeKey(loc.Key) {
				bad(w, 400, "所选文件不属于此录像库或已不存在")
				return
			}
			for _, j := range jobs {
				if j.Kind == "ingest" && !terminalJob(j.State) && j.Target == id && (j.ChannelID == "" || j.ChannelID == seg.ChannelID) {
					bad(w, 409, "所选通道仍有分片正在归档，请稍后重试")
					return
				}
			}
			locations = append(locations, loc)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	deleted := []string{}
	failed := []string{}
	var freedBytes int64
	for _, loc := range locations {
		if err = s.deleteObject(ctx, l, loc.Key); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = append(failed, loc.ID)
			continue
		}
		if err = s.deleteObject(ctx, l, loc.Key+".meta.json"); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = append(failed, loc.ID)
			continue
		}
		if _, err = s.store.db.Exec("DELETE FROM locations WHERE id=?", loc.ID); err != nil {
			failed = append(failed, loc.ID)
			continue
		}
		deleted = append(deleted, loc.ID)
		freedBytes += loc.Size
	}
	_, _ = s.store.db.Exec("DELETE FROM segments WHERE NOT EXISTS (SELECT 1 FROM locations WHERE locations.segment=segments.id)")
	jsonResponse(w, map[string]any{"deleted": deleted, "deleted_count": len(deleted), "freed_bytes": freedBytes, "failed": failed, "message": fmt.Sprintf("已删除 %d 个文件，失败 %d 个", len(deleted), len(failed))})
}
