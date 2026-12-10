package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func replayMode(j Job) string {
	if j.PlaybackMode == "" {
		return "compatible"
	}
	return j.PlaybackMode
}

func (s *Server) publicJob(j Job) Job {
	if j.State == "cancelled" {
		s.jobsMu.Lock()
		active := s.activeJobs[j.ID]
		s.jobsMu.Unlock()
		if active {
			j.State = "stopping"
		}
	}
	if hlsReplay(j) && (j.State == "running" || j.State == "completed") {
		j.PlaybackFormat = "hls"
		j.Ready = s.replayReady(j)
	}
	j.Artifact = ""
	if j.Kind == "ingest" {
		j.Source = ""
	}
	return j
}

func replayArtifactExists(j Job) bool {
	if !hlsReplay(j) {
		info, e := os.Stat(j.Artifact)
		return e == nil && info.Mode().IsRegular()
	}
	raw, e := os.ReadFile(j.Artifact)
	if e != nil || len(raw) > 1<<20 || !strings.Contains(string(raw), "#EXT-X-ENDLIST") {
		return false
	}
	found, initialized := false, false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		file := ""
		if strings.HasPrefix(line, "#EXT-X-MAP:") {
			file = "init.mp4"
			initialized = true
		} else if line != "" && !strings.HasPrefix(line, "#") {
			file = line
			found = true
		}
		if file != "" {
			if !replayFileName.MatchString(file) || file == "index.m3u8" {
				return false
			}
			info, e := os.Stat(filepath.Join(filepath.Dir(j.Artifact), file))
			if e != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return false
			}
		}
	}
	return found && initialized
}
func (s *Server) replayReady(j Job) bool {
	if j.Artifact == "" || !within(s.cfg.DataDir, j.Artifact) {
		return false
	}
	b, e := os.ReadFile(j.Artifact)
	return e == nil && strings.Contains(string(b), "#EXTINF:")
}

func (s *Server) makeStreamingReplay(ctx context.Context, j *Job, seg Segment, dir string) error {
	name, closeSource, e := s.replaySource(ctx, seg)
	if e != nil {
		return e
	}
	defer closeSource()
	start := j.Start
	if start.IsZero() {
		start = seg.Start
	}
	if start.Before(seg.Start) || !start.Before(seg.End) {
		return errors.New("回放时间不在分片范围内")
	}
	playlist := filepath.Join(dir, "index.m3u8")
	j.Artifact = playlist
	s.progress(j, j.Progress)
	duration := seg.End.Sub(start)
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		"-ss", fmt.Sprintf("%.6f", start.Sub(seg.Start).Seconds()), "-threads", "2"}
	args = append(args, replayInputArgs(name)...)
	args = append(args, "-i", name,
		"-t", fmt.Sprintf("%.6f", duration.Seconds()), "-map", "0:v:0", "-map", "0:a:0?",
		"-vf", "scale=w='min(1280,iw)':h='min(720,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-crf", "24", "-pix_fmt", "yuv420p",
		"-force_key_frames", "expr:gte(t,n_forced*2)", "-sc_threshold", "0",
		"-c:a", "aac", "-b:a", "96k", "-f", "hls", "-hls_time", "2", "-hls_playlist_type", "event",
		"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4",
		"-hls_segment_filename", filepath.Join(dir, "segment-%06d.m4s"),
		"-hls_flags", "independent_segments+temp_file", playlist)
	if e = s.runMediaProgress(ctx, func(done time.Duration) {
		j.Ready = s.replayReady(*j)
		s.progress(j, min(99, int(done*100/duration)))
	}, args...); e != nil {
		return errors.New("兼容流生成失败，请重试并检查 FFmpeg")
	}
	j.Ready = s.replayReady(*j)
	if !j.Ready {
		return errors.New("兼容流未产生可播放分片")
	}
	return nil
}

var replayFileName = regexp.MustCompile(`^(index\.m3u8|init\.mp4|segment-[0-9]{6}\.m4s)$`)

func (s *Server) serveReplayHLS(w http.ResponseWriter, r *http.Request, id, file string) {
	var j Job
	if !replayFileName.MatchString(file) || s.store.get("jobs", id, &j) != nil || j.Kind != "replay" || !hlsReplay(j) || j.Artifact == "" || (j.State != "running" && j.State != "completed") {
		bad(w, 404, "回放分片不存在")
		return
	}
	name := filepath.Join(filepath.Dir(j.Artifact), file)
	if !within(filepath.Join(s.cfg.DataDir, "exports", j.ID), name) {
		bad(w, 403, "回放路径无效")
		return
	}
	f, e := os.Open(name)
	if e != nil {
		bad(w, 404, "回放分片尚未生成或已过期")
		return
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		bad(w, 500, "回放分片不可读取")
		return
	}
	switch filepath.Ext(file) {
	case ".m3u8":
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		raw, e := io.ReadAll(io.LimitReader(f, 1<<20))
		if e != nil {
			bad(w, 503, "回放清单读取失败")
			return
		}
		playlist := strings.Replace(string(raw), "#EXTM3U\n", "#EXTM3U\n#EXT-X-START:TIME-OFFSET=0,PRECISE=YES\n", 1)
		http.ServeContent(w, r, file, info.ModTime(), strings.NewReader(playlist))
		return
	case ".mp4":
		w.Header().Set("Content-Type", "video/mp4")
	case ".m4s":
		w.Header().Set("Content-Type", "video/iso.segment")
	}
	http.ServeContent(w, r, file, info.ModTime(), f)
}

func (s *Server) clipSource(ctx context.Context, seg Segment) (string, error) {
	// Prefer a verified local copy, retaining fallback to other libraries.
	sort.SliceStable(seg.Locations, func(i, k int) bool {
		l, _ := s.library(seg.Locations[i].LibraryID)
		r, _ := s.library(seg.Locations[k].LibraryID)
		return !remoteLibrary(l) && remoteLibrary(r)
	})
	for _, loc := range seg.Locations {
		if name, e := s.materialize(ctx, loc); e == nil {
			return name, nil
		}
	}
	return "", errors.New("录像副本暂时不可用")
}

func (s *Server) makeNativeReplay(ctx context.Context, j *Job, seg Segment, dir string) error {
	if seg.Codec != "hevc" && seg.Codec != "h265" && seg.Codec != "h264" {
		return errors.New("原始视频编码不支持快速回放，请切换兼容模式")
	}
	name, closeSource, e := s.replaySource(ctx, seg)
	if e != nil {
		return e
	}
	defer closeSource()
	playlist := filepath.Join(dir, "index.m3u8")
	j.Artifact = playlist
	s.progress(j, j.Progress)
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}
	args = append(args, replayInputArgs(name)...)
	args = append(args, "-i", name, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "copy")
	if seg.Codec == "hevc" || seg.Codec == "h265" {
		args = append(args, "-tag:v", "hvc1")
	}
	args = append(args, "-c:a", "aac", "-b:a", "96k", "-f", "hls", "-hls_time", "2", "-hls_playlist_type", "event",
		"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4", "-hls_segment_filename", filepath.Join(dir, "segment-%06d.m4s"), "-hls_flags", "independent_segments+temp_file", playlist)
	if e = s.runMediaProgress(ctx, func(done time.Duration) {
		j.Ready = s.replayReady(*j)
		if duration := seg.End.Sub(seg.Start); duration > 0 {
			s.progress(j, min(99, int(done*100/duration)))
		}
	}, args...); e != nil {
		return errors.New("原画分段封装失败，请重试或切换兼容播放")
	}
	j.Ready = s.replayReady(*j)
	if !j.Ready {
		return errors.New("原画封装未产生可播放分片")
	}
	return nil
}
