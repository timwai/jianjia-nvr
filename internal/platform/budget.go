package platform

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func (s *Server) cacheBudget(additional int64) error {
	if additional < 0 || additional > s.cfg.CacheBytes || s.cacheUsed() > s.cfg.CacheBytes-additional {
		return errors.New("本地缓存配额不足，唯一暂存副本已保留")
	}
	if free, e := s.freeBytes(s.cfg.DataDir); e == nil && free < uint64(additional)+(128<<20) {
		return errors.New("本地可用空间不足，已停止写入以保留暂存副本")
	}
	return nil
}

// Bound transcoding while it runs: one long source segment must not fill the
// volume before an after-the-fact quota check can run.
func (s *Server) runMedia(ctx context.Context, args ...string) error {
	return s.runMediaProgress(ctx, nil, args...)
}

func (s *Server) runMediaProgress(ctx context.Context, progress func(time.Duration), args ...string) error {
	if e := s.cacheBudget(0); e != nil {
		return e
	}
	commandCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if progress != nil {
		args = append([]string{"-progress", "pipe:1", "-nostats"}, args...)
	}
	cmd := exec.CommandContext(commandCtx, s.cfg.FFmpeg, args...)
	if progress != nil {
		cmd.Stdout = &mediaProgressWriter{update: progress}
	}
	cmd.WaitDelay = 2 * time.Second
	if e := cmd.Start(); e != nil {
		return e
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case e := <-done:
			if e == nil {
				return s.cacheBudget(0)
			}
			return e
		case <-ticker.C:
			if e := s.cacheBudget(0); e != nil {
				cancel()
				<-done
				return e
			}
		}
	}
}

type mediaProgressWriter struct {
	pending string
	last    time.Duration
	update  func(time.Duration)
}

func (w *mediaProgressWriter) Write(p []byte) (int, error) {
	w.pending += string(p)
	for {
		line, rest, ok := strings.Cut(w.pending, "\n")
		if !ok {
			break
		}
		w.pending = rest
		if value, ok := strings.CutPrefix(line, "out_time_us="); ok {
			if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && n > 0 {
				d := time.Duration(n) * time.Microsecond
				if d-w.last >= time.Second {
					w.last = d
					w.update(d)
				}
			}
		}
	}
	if len(w.pending) > 4096 {
		w.pending = ""
	}
	return len(p), nil
}
