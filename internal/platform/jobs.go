package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (s *Server) newJob(j Job) (Job, error) {
	if j.Kind == "replay" && replayMode(j) == "stream" {
		seg, _, e := s.store.location(j.Source)
		if e != nil {
			return j, errors.New("录像已不存在")
		}
		if j.Start.IsZero() || j.Start.Before(seg.Start) && seg.Start.Sub(j.Start) <= time.Millisecond {
			j.Start = seg.Start
		}
		if j.Start.Before(seg.Start) || !j.Start.Before(seg.End) {
			return j, errors.New("回放时间不在分片范围内")
		}
	}
	s.jobQueueMu.Lock()
	defer s.jobQueueMu.Unlock()
	jobs, e := readAll[Job](s.store, "jobs")
	if e != nil {
		return j, e
	}
	pending := 0
	for _, old := range jobs {
		if j.Kind == "replay" && old.Kind == "replay" && old.Source == j.Source && old.Owner == j.Owner && replayMode(old) == replayMode(j) && old.Start.Equal(j.Start) {
			if old.State == "queued" || old.State == "running" {
				return old, nil
			}
			if old.State == "completed" && time.Since(old.Updated) < 24*time.Hour {
				if _, e := os.Stat(old.Artifact); e == nil {
					return old, nil
				}
			}
		}
		if old.State == "queued" || old.State == "running" {
			pending++
		}
		if j.Kind == "ingest" && old.Kind == j.Kind && old.Source == j.Source && old.State != "completed" {
			return old, nil
		}
	}
	if pending >= 1000 {
		return j, errors.New("任务队列已满，文件仍保留在本地")
	}
	j.ID = uid()
	j.State = "queued"
	j.Created = time.Now().UTC()
	j.Updated = j.Created
	e = s.store.put("jobs", j.ID, j)
	if e == nil {
		s.wakeJobs()
	}
	return j, e
}
func (s *Server) wakeJobs() {
	select {
	case s.jobWake <- struct{}{}:
	default:
	}
}
func (s *Server) runJobs() {
	s.jobQueueMu.Lock()
	defer s.jobQueueMu.Unlock()
	jobs, e := readAll[Job](s.store, "jobs")
	if e != nil {
		return
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Created.Before(jobs[j].Created) })
	for _, j := range jobs {
		if j.State != "queued" {
			continue
		}
		s.jobsMu.Lock()
		if len(s.activeJobs) >= 2 {
			s.jobsMu.Unlock()
			return
		}
		if s.activeJobs[j.ID] {
			s.jobsMu.Unlock()
			continue
		}
		s.activeJobs[j.ID] = true
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Minute)
		done := make(chan struct{})
		s.jobCancels[j.ID] = cancel
		s.jobDone[j.ID] = done
		j.State = "running"
		j.Attempt++
		j.Updated = time.Now().UTC()
		if err := s.store.put("jobs", j.ID, j); err != nil {
			cancel()
			delete(s.activeJobs, j.ID)
			delete(s.jobCancels, j.ID)
			delete(s.jobDone, j.ID)
			close(done)
			s.jobsMu.Unlock()
			continue
		}
		s.jobsMu.Unlock()
		s.wg.Add(1)
		go func(j Job) {
			defer s.wg.Done()
			defer func() {
				s.jobsMu.Lock()
				delete(s.activeJobs, j.ID)
				delete(s.jobCancels, j.ID)
				delete(s.jobDone, j.ID)
				close(done)
				s.jobsMu.Unlock()
				s.wakeJobs()
			}()
			defer cancel()
			if j.Kind != "ingest" {
				s.artifactMu.RLock()
				defer s.artifactMu.RUnlock()
			}
			e := s.executeJob(ctx, &j)
			s.jobQueueMu.Lock()
			defer s.jobQueueMu.Unlock()
			var latest Job
			_ = s.store.get("jobs", j.ID, &latest)
			j.Updated = time.Now().UTC()
			if latest.State == "cancelled" {
				j.State = "cancelled"
				j.Error = "已由用户停止，已完成的备份副本保留"
			} else if e != nil {
				j.State = "failed"
				if s.ctx.Err() != nil {
					j.State = "interrupted"
				}
				j.Error = e.Error()
				_ = s.store.put("jobs", j.ID, j)
				scope := j.ID
				if (j.Kind == "copy" || j.Kind == "snapshot") && j.Target != "" {
					scope = j.Kind + ":" + j.Target
				}
				if j.Kind == "ingest" {
					s.raise("upload", j.Target, "分片归档失败，本地暂存已保留", "critical")
				} else {
					s.raise("job", scope, jobName(j.Kind)+"失败："+j.Error, "warning")
				}
			} else {
				j.State = "completed"
				j.Progress = 100
				j.Error = ""
				s.resolve("job", j.ID)
				if j.Kind == "copy" || j.Kind == "snapshot" {
					s.resolve("job", j.Kind+":"+j.Target)
				}
			}
			_ = s.store.put("jobs", j.ID, j)
		}(j)
	}
}
func jobName(kind string) string {
	switch kind {
	case "ingest":
		return "分片归档"
	case "copy":
		return "录像备份"
	case "snapshot":
		return "配置与索引备份"
	case "reindex":
		return "索引重建"
	case "replay":
		return "兼容回放"
	case "export":
		return "录像导出"
	}
	return "任务"
}
func (s *Server) progress(j *Job, n int) {
	s.jobQueueMu.Lock()
	defer s.jobQueueMu.Unlock()
	var latest Job
	if s.store.get("jobs", j.ID, &latest) == nil && latest.State == "cancelled" {
		return
	}
	j.Progress = n
	j.Updated = time.Now().UTC()
	_ = s.store.put("jobs", j.ID, j)
}
func (s *Server) executeJob(ctx context.Context, j *Job) error {
	switch j.Kind {
	case "ingest":
		// Source is constructed by the recorder; never accepted as a path from an API client.
		if !within(filepath.Join(s.cfg.DataDir, "stage"), j.Source) {
			return errors.New("暂存路径无效")
		}
		b, e := os.ReadFile(j.Source)
		if e != nil {
			return errors.New("暂存清单不存在")
		}
		var p pendingSegment
		if e = json.Unmarshal(b, &p); e != nil {
			return e
		}
		if !within(filepath.Join(s.cfg.DataDir, "stage"), p.Filename) || !safeKey(p.Key) {
			return errors.New("暂存文件路径无效")
		}
		l, e := s.library(p.LibraryID)
		if e != nil {
			return errors.New("录像库不存在")
		}
		if _, e = os.Stat(p.Filename); os.IsNotExist(e) {
			seg, loc, lookupErr := s.store.location(stable(l.ID + ":" + p.Key))
			if lookupErr != nil || seg.ID != p.Segment.ID || s.verifyObject(ctx, l, loc.Key, loc.Size, loc.SHA256) != nil {
				return errors.New("暂存文件丢失，且没有可校验的归档副本")
			}
			return s.finishIngest(j, p)
		}
		loc, e := s.saveCopy(ctx, p.Segment, l, p.Key, p.Filename)
		if e != nil {
			s.raise("upload", p.LibraryID, "分片未能归档，本地暂存已保留", "critical")
			return errors.New("归档失败，请检查目标库、容量和连接")
		}
		s.resolve("storage", p.LibraryID)
		s.sampleDecode(ctx, p.Segment, loc, p.Filename)
		return s.finishIngest(j, p)
	case "copy":
		target, e := s.library(j.Target)
		if e != nil {
			return errors.New("目标库不存在")
		}
		count, e := s.store.segmentCount(j.ChannelID, j.Source, j.Start, j.End)
		if e != nil {
			return e
		}
		if count == 0 {
			return errors.New("所选范围内没有录像")
		}
		i := 0
		return s.store.walkSegments(ctx, j.ChannelID, j.Source, j.Start, j.End, func(seg Segment) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			exists := false
			for _, loc := range seg.Locations {
				if loc.LibraryID == target.ID {
					exists = true
				}
			}
			if _, existing, e := s.store.location(stable(target.ID + ":" + seg.Locations[0].Key)); e == nil && existing.SegmentID == seg.ID {
				exists = s.verifyObject(ctx, target, existing.Key, existing.Size, existing.SHA256) == nil
			}
			if !exists {
				loc := seg.Locations[0]
				var filename string
				var e error
				for _, candidate := range seg.Locations {
					if candidate.LibraryID == target.ID {
						continue
					}
					filename, e = s.materialize(ctx, candidate)
					if e == nil {
						loc = candidate
						break
					}
				}
				if filename == "" || e != nil {
					return errors.New("可读取的来源副本不存在")
				}
				if _, e = s.saveCopy(ctx, seg, target, loc.Key, filename); e != nil {
					return errors.New("写入备份库失败，源文件保持可用")
				}
			}
			i++
			s.progress(j, i*100/count)
			return nil
		})
	case "reindex":
		l, e := s.library(j.Target)
		if e != nil {
			return errors.New("录像库不存在")
		}
		return s.reindex(ctx, l)
	case "snapshot":
		return s.createSnapshot(ctx, j)
	case "replay", "export":
		return s.makeClip(ctx, j)
	}
	return errors.New("不支持的任务")
}
func concatPath(p string) string { return "file '" + strings.ReplaceAll(p, "'", "'\\''") + "'\n" }
func (s *Server) makeClip(ctx context.Context, j *Job) error {
	var segments []Segment
	if j.Kind == "replay" {
		seg, loc, e := s.store.location(j.Source)
		if e != nil {
			return errors.New("录像已不存在")
		}
		seg.Locations = []Location{loc}
		if copies, e := s.store.segments(seg.ChannelID, "", seg.Start, seg.End); e == nil {
			for _, copy := range copies {
				if copy.ID == seg.ID {
					seg.Locations = copy.Locations
					break
				}
			}
		}
		segments = []Segment{seg}
	} else {
		var e error
		e = s.store.walkSegments(ctx, j.ChannelID, "", j.Start, j.End, func(seg Segment) error {
			segments = append(segments, seg)
			if len(segments) > 50000 {
				return errors.New("导出分片过多，请缩小时间范围")
			}
			return nil
		})
		if e != nil {
			return e
		}
	}
	if len(segments) == 0 {
		return errors.New("所选时间范围内没有录像")
	}
	spans := make([]clipSpan, 0, len(segments))
	if j.Kind == "export" {
		var e error
		spans, e = exportSpans(segments, j.Start, j.End)
		if e != nil {
			return e
		}
	} else {
		for _, seg := range segments {
			spans = append(spans, clipSpan{Segment: seg, Start: seg.Start, End: seg.End})
		}
	}
	if e := s.cacheBudget(0); e != nil {
		return e
	}
	dir := filepath.Join(s.cfg.DataDir, "exports", j.ID)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
		}
	}()
	if j.Kind == "replay" && replayMode(*j) == "native" {
		e := s.makeNativeReplay(ctx, j, segments[0], dir)
		complete = e == nil
		return e
	}
	if j.Kind == "replay" && replayMode(*j) == "stream" {
		e := s.makeStreamingReplay(ctx, j, segments[0], dir)
		complete = e == nil
		return e
	}
	var list strings.Builder
	for i, span := range spans {
		seg := span.Segment
		if len(seg.Locations) == 0 {
			continue
		}
		filename, e := s.clipSource(ctx, seg)
		if e != nil {
			return e
		}
		start, end := span.Start, span.End
		if !end.After(start) {
			continue
		}
		part := filepath.Join(dir, fmt.Sprintf("part-%06d.mp4", i))
		preset := "veryfast"
		if j.Kind == "replay" {
			preset = "ultrafast"
		}
		args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-ss", fmt.Sprintf("%.6f", start.Sub(seg.Start).Seconds()), "-i", filename, "-t", fmt.Sprintf("%.6f", end.Sub(start).Seconds()), "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "libx264", "-preset", preset, "-threads", "2", "-crf", "24", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", part}
		if e = s.runMediaProgress(ctx, func(done time.Duration) {
			n := min(89, int(done*90/(end.Sub(start))))
			s.progress(j, (i*90+n)/len(spans))
		}, args...); e != nil {
			return errors.New("兼容转码失败，请检查 FFmpeg 的 H.264 编码支持")
		}
		list.WriteString(concatPath(part))
		s.progress(j, (i+1)*90/len(spans))
		if s.cacheUsed() > s.cfg.CacheBytes {
			return errors.New("转码已停止，本地缓存配额不足")
		}
	}
	listName := filepath.Join(dir, "concat.txt")
	if e := os.WriteFile(listName, []byte(list.String()), 0600); e != nil {
		return e
	}
	out := filepath.Join(dir, "video.mp4")
	tmp := filepath.Join(dir, "video.writing.mp4")
	if e := s.runMedia(ctx, "-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-f", "concat", "-safe", "0", "-i", listName, "-c", "copy", "-movflags", "+faststart", tmp); e != nil {
		return errors.New("录像合并失败")
	}
	if e := os.Rename(tmp, out); e != nil {
		return e
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.Name() != "video.mp4" {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
	complete = true
	j.Artifact = out
	return nil
}
func (s *Server) recoverPending() {
	s.recoverSessions()
	s.enqueuePending()
}
func (s *Server) enqueuePending() {
	jobs, _ := readAll[Job](s.store, "jobs")
	known := map[string]bool{}
	for _, j := range jobs {
		if j.Kind == "ingest" && j.State != "completed" {
			known[j.Source] = true
		}
	}
	_ = filepath.WalkDir(filepath.Join(s.cfg.DataDir, "stage"), func(name string, d os.DirEntry, e error) error {
		if e == nil && !d.IsDir() && strings.HasSuffix(name, ".pending.json") && !known[name] {
			var p pendingSegment
			if b, e := os.ReadFile(name); e == nil && json.Unmarshal(b, &p) == nil {
				_, _ = s.newJob(Job{Kind: "ingest", Source: name, Target: p.LibraryID, ChannelID: p.Segment.ChannelID})
			}
		}
		return nil
	})
}
