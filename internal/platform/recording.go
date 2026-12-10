package platform

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type pendingSegment struct {
	Segment   Segment `json:"segment"`
	LibraryID string  `json:"library_id"`
	Key       string  `json:"key"`
	Filename  string  `json:"filename"`
}
type recordingSession struct {
	ChannelID   string    `json:"channel_id"`
	ChannelName string    `json:"channel_name,omitempty"`
	LibraryID   string    `json:"library_id"`
	Anchor      time.Time `json:"anchor"`
}

func sanitizePathSegment(name string) string {
	var b strings.Builder
	lastSep := false
	count := 0
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune(`/ \:*?"<>|·`, r) {
			if b.Len() > 0 && !lastSep {
				b.WriteByte('-')
				lastSep = true
				count++
			}
			continue
		}
		if r == '-' || r == '_' {
			if b.Len() == 0 || lastSep {
				continue
			}
			b.WriteRune(r)
			lastSep = true
			count++
			continue
		}
		b.WriteRune(r)
		lastSep = false
		count++
		if count >= 40 {
			break
		}
	}
	return strings.Trim(b.String(), ".-_ ")
}

func (s *Server) channelFolderName(channelID, fallbackName string) string {
	name := ""
	if s.controlMu.TryRLock() {
		if ch, ok := s.channel(channelID); ok && ch.Name != "" {
			name = ch.Name
		}
		s.controlMu.RUnlock()
	}
	if name == "" {
		var ch Channel
		if s.store.get("channels", channelID, &ch) == nil && ch.Name != "" {
			name = ch.Name
		}
	}
	if name == "" {
		name = fallbackName
	}
	clean := sanitizePathSegment(name)
	if clean == "" || clean == channelID {
		return channelID
	}
	return clean + "_" + channelID
}

func (s *Server) recordingKey(seg Segment, fallbackName string) string {
	zone := s.recordingZone()
	start := seg.Start.In(zone)
	end := seg.End.In(zone)
	folder := s.channelFolderName(seg.ChannelID, fallbackName)
	dateDir := start.Format("2006-01-02")
	hourDir := start.Format("15")
	fileBase := fmt.Sprintf("%s_%s-%s_%s.mkv", start.Format("20060102"), start.Format("150405"), end.Format("150405"), seg.ID)
	key := fmt.Sprintf("recordings/%s/%s/%s/%s", folder, dateDir, hourDir, fileBase)
	if !safeKey(key) {
		return fmt.Sprintf("recordings/%s/%s/%s/%s", seg.ChannelID, dateDir, hourDir, fileBase)
	}
	return key
}

type probeInfo struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func (s *Server) probe(ctx context.Context, name string) (probeInfo, error) {
	var info probeInfo
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	b, e := exec.CommandContext(ctx, s.cfg.FFprobe, "-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height:format=duration", "-of", "json", name).Output()
	if e != nil {
		return info, errors.New("无法读取录像媒体信息")
	}
	e = json.Unmarshal(b, &info)
	return info, e
}
func (s *Server) supervise(ctx context.Context, p Policy) {
	delay := 3 * time.Second
	failed := map[string]time.Time{}
	for ctx.Err() == nil {
		start := time.Now()
		c, _ := s.channelSnapshot(ctx, p.ID)
		selected := p
		selected.Stream = nextConnection(c, failed)
		e := s.record(ctx, selected)
		if ctx.Err() != nil {
			return
		}
		message := "连接中断，稍后重连"
		if e != nil {
			message = e.Error()
		}
		s.setHealth(p.ID, func(h *Health) { h.State = "unavailable"; h.Reason = message })
		var auth Alert
		var storage Alert
		if s.store.get("alerts", stable("auth:"+p.ID), &auth) == nil && auth.State == "active" {
			s.setHealth(p.ID, func(h *Health) { h.State = "auth_required"; h.Reason = "小米授权需要重新验证" })
		} else if s.store.get("alerts", stable("storage:"+p.LibraryID), &storage) == nil && storage.State == "active" {
			s.setHealth(p.ID, func(h *Health) { h.State = "storage_unavailable"; h.Reason = storage.Message })
		} else if strings.Contains(message, "空间") || strings.Contains(message, "配额") || strings.Contains(message, "只读") {
			rule := "storage"
			scope := p.LibraryID
			if strings.Contains(message, "配额") {
				rule = "quota"
			}
			if strings.Contains(message, "暂存") || strings.Contains(message, "缓存") {
				rule = "cache"
				scope = "stage"
			}
			s.raise(rule, scope, message, "critical")
			s.setHealth(p.ID, func(h *Health) { h.State = "storage_unavailable"; h.Reason = message })
		} else {
			s.raise("stream", p.ID, message, "critical")
		}
		if time.Since(start) > time.Minute {
			delay = 3 * time.Second
			failed = map[string]time.Time{}
		}
		failed[connectionIdentity(c, selected.Stream)] = time.Now()
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < time.Minute {
			delay *= 2
		}
	}
}
func (s *Server) record(ctx context.Context, p Policy) error {
	defer s.persistHealth(p.ID)
	recordCtx, cancelRecord := context.WithCancel(ctx)
	defer cancelRecord()
	channel, ok := s.channelSnapshot(ctx, p.ID)
	if !ok {
		return errors.New("摄像头已移除")
	}
	library, e := s.library(p.LibraryID)
	if e != nil {
		return errors.New("录像目标库不存在")
	}
	if !library.Writable {
		return errors.New("录像库只读")
	}
	checkCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	if q, d := s.libraryNeedsSpace(library, 1, 0); q || d {
		_ = s.ensureLibrarySpace(checkCtx, library, 1)
		if latest, latestErr := s.library(library.ID); latestErr == nil {
			library = latest
		}
	}
	e = s.checkLibrary(checkCtx, library)
	cancel()
	if e != nil {
		s.raise("storage", library.ID, e.Error(), "critical")
		return e
	}
	s.resolve("storage", library.ID)
	if library.QuotaBytes > 0 && s.libraryUsed(library.ID) >= library.QuotaBytes {
		return errors.New("录像库配额已用尽")
	}
	s.resolve("quota", library.ID)
	if e = s.cacheBudget(0); e != nil {
		return e
	}
	s.resolve("cache", "stage")
	dir := filepath.Join(s.cfg.DataDir, "stage", channel.ID, uid())
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	playlist := filepath.Join(dir, "segments.csv")
	meta := recordingSession{ChannelID: p.ID, ChannelName: channel.Name, LibraryID: p.LibraryID, Anchor: time.Now().UTC()}
	if e = atomicJSON(filepath.Join(dir, "session.json"), meta); e != nil {
		return e
	}
	stream := p.Stream
	if stream == "" {
		stream = channel.Stream
	}
	cmd := exec.CommandContext(recordCtx, s.cfg.FFmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-rtsp_transport", "tcp", "-timeout", "20000000", "-i", s.rtspURL(stream),
		"-map", "0:v:0", "-map", "0:a:0?", "-c", "copy",
		"-f", "segment", "-segment_format", "matroska", "-segment_time", strconv.Itoa(s.cfg.SegmentSeconds),
		"-segment_list", playlist, "-segment_list_type", "csv", "-reset_timestamps", "1",
		"-progress", "pipe:1", "-stats_period", "1", filepath.Join(dir, "%08d.mkv"))
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if e := cmd.Process.Signal(os.Interrupt); e != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	cmd.Stderr = io.Discard
	if e = cmd.Start(); e != nil {
		return errors.New("无法启动 FFmpeg，请检查本地安装")
	}
	s.setHealth(p.ID, func(h *Health) {
		h.SessionStart = time.Now().UTC()
		h.Stream = stream
		h.State = "receiving"
		h.Reason = "等待本次连接的视频帧"
	})
	progress := make(chan int64, 8)
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		scan := bufio.NewScanner(stdout)
		var last int64 = -1
		var frame, lastFrame int64
		for scan.Scan() {
			line := scan.Text()
			if strings.HasPrefix(line, "frame=") {
				frame, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "frame=")), 10, 64)
			}
			if strings.HasPrefix(line, "out_time_us=") {
				n, e := strconv.ParseInt(strings.TrimPrefix(line, "out_time_us="), 10, 64)
				if e == nil && n > last && n >= 0 && frame > lastFrame {
					last = n
					lastFrame = frame
					select {
					case progress <- n:
					default:
					}
				}
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	anchor := meta.Anchor
	anchored := false
	seen := map[string]bool{}
	seal := func() {
		f, e := os.Open(playlist)
		if e != nil {
			return
		}
		rows, e := csv.NewReader(f).ReadAll()
		f.Close()
		if e != nil {
			return
		}
		for _, row := range rows {
			if len(row) != 3 || seen[row[0]] {
				continue
			}
			filename := row[0]
			if !filepath.IsAbs(filename) {
				filename = filepath.Join(dir, filename)
			}
			if filepath.Dir(filename) != dir {
				continue
			}
			start, er1 := strconv.ParseFloat(row[1], 64)
			end, er2 := strconv.ParseFloat(row[2], 64)
			if er1 != nil || er2 != nil || end <= start {
				continue
			}
			info, err := s.probe(context.Background(), filename)
			if err != nil {
				continue
			}
			seg := Segment{ID: stable(filepath.Base(dir) + ":" + filepath.Base(filename)), ChannelID: p.ID, Start: anchor.Add(time.Duration(start * float64(time.Second))), End: anchor.Add(time.Duration(end * float64(time.Second)))}
			for _, v := range info.Streams {
				if v.CodecType == "video" {
					seg.Codec = v.CodecName
					seg.Width = v.Width
					seg.Height = v.Height
				}
			}
			if seg.Codec == "" {
				continue
			}
			pending := pendingSegment{Segment: seg, LibraryID: p.LibraryID, Key: s.recordingKey(seg, meta.ChannelName), Filename: filename}
			if atomicJSON(filename+".pending.json", pending) != nil {
				continue
			}
			seen[row[0]] = true
			var previous time.Time
			s.healthMu.Lock()
			previous = s.health[p.ID].LastSegment
			s.healthMu.Unlock()
			if !previous.IsZero() && seg.Start.Sub(previous) > 2*time.Second {
				gap := Gap{ID: uid(), ChannelID: p.ID, Start: previous, End: seg.Start, Reason: "媒体中断或录像暂停"}
				_ = s.store.put("gaps", gap.ID, gap)
				s.raise("gap", p.ID, "已发现录像缺口，请检查时间轴", "warning")
			}
			s.setHealth(p.ID, func(h *Health) {
				h.LastSegment = seg.End
				h.State = "recording"
				h.Reason = "媒体持续接收，分片已完成"
			})
			if _, err = s.newJob(Job{Kind: "ingest", Source: filename + ".pending.json", Target: p.LibraryID, ChannelID: p.ID}); err != nil {
				s.raise("upload", p.LibraryID, "分片任务创建失败，文件已保留", "critical")
			}
		}
	}
	for {
		select {
		case n := <-progress:
			now := time.Now().UTC()
			if !anchored {
				anchor = now.Add(-time.Duration(n) * time.Microsecond)
				anchored = true
				meta.Anchor = anchor
				_ = atomicJSON(filepath.Join(dir, "session.json"), meta)
			}
			s.setHealth(p.ID, func(h *Health) {
				h.LastMedia = now
				h.State = "receiving"
				if !h.LastSegment.Before(h.SessionStart) {
					h.State = "recording"
				}
				h.Reason = "正在接收实际媒体"
			})
			s.resolve("stream", p.ID)
			s.resolve("auth", p.ID)
		case <-ticker.C:
			seal()
			if budgetErr := s.cacheBudget(0); budgetErr != nil {
				cancelRecord()
				<-done
				<-progressDone
				seal()
				return budgetErr
			}
		case e := <-done:
			<-progressDone
			// Drain progress before anchoring the last closed segment.
		drain:
			for {
				select {
				case n := <-progress:
					if !anchored {
						anchor = time.Now().UTC().Add(-time.Duration(n) * time.Microsecond)
						anchored = true
					}
				default:
					break drain
				}
			}
			seal()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if e != nil {
				return errors.New("未收到可持续录像的媒体，连接或授权可能失效")
			}
			return errors.New("媒体连接已结束")
		}
	}
}
func (s *Server) cacheUsed() int64 {
	var n int64
	for _, sub := range []string{"stage", "cache", "exports", "recovery"} {
		_ = filepath.WalkDir(filepath.Join(s.cfg.DataDir, sub), func(p string, d os.DirEntry, e error) error {
			if e == nil && !d.IsDir() {
				if i, e := d.Info(); e == nil {
					n += i.Size()
				}
			}
			return nil
		})
	}
	return n
}
func (s *Server) materialize(ctx context.Context, loc Location) (string, error) {
	if !safeKey(loc.Key) || !validDigest(loc.SHA256) || loc.Size <= 0 {
		return "", errors.New("录像位置或校验值无效")
	}
	l, e := s.library(loc.LibraryID)
	if e != nil {
		return "", e
	}
	if !remoteLibrary(l) {
		root, e := s.localRoot(l)
		if e != nil {
			return "", e
		}
		defer root.Close()
		// FFmpeg opens a normal path. Resolve it now and keep it under the validated library root.
		p, e := filepath.EvalSymlinks(filepath.Join(l.Path, filepath.FromSlash(loc.Key)))
		if e != nil || !within(l.Path, p) {
			return "", errors.New("录像路径不可访问")
		}
		if n, sha, e := hashFile(p); e != nil || n != loc.Size || sha != loc.SHA256 {
			return "", errors.New("本地录像副本校验失败")
		}
		return p, nil
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	name := filepath.Join(s.cfg.DataDir, "cache", loc.SHA256+".mkv")
	if n, sha, e := hashFile(name); e == nil && n == loc.Size && sha == loc.SHA256 {
		_ = os.Chtimes(name, time.Now(), time.Now())
		return name, nil
	}
	if e = s.cacheBudget(loc.Size); e != nil {
		return "", e
	}
	if e = os.MkdirAll(filepath.Dir(name), 0700); e != nil {
		return "", e
	}
	r, e := s.readObject(ctx, l, loc.Key)
	if e != nil {
		return "", e
	}
	defer r.Close()
	tmp := name + ".writing"
	defer os.Remove(tmp)
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	n, e := io.Copy(f, io.LimitReader(r, loc.Size+1))
	f.Close()
	if e != nil {
		return "", e
	}
	if n != loc.Size {
		return "", errors.New("对象大小不符")
	}
	_, sha, e := hashFile(tmp)
	if e != nil || sha != loc.SHA256 {
		return "", errors.New("缓存校验失败")
	}
	e = os.Rename(tmp, name)
	return name, e
}
