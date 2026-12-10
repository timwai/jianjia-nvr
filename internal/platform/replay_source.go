package platform

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
)

type replayObject interface {
	io.ReaderAt
	io.Closer
}
type smbReplayObject struct{ *smbReader }

func (f smbReplayObject) ReadAt(p []byte, off int64) (int, error) {
	return f.ReadCloser.(io.ReaderAt).ReadAt(p, off)
}
func (s *Server) openReplayObject(ctx context.Context, l Library, loc Location) (replayObject, error) {
	switch l.Type {
	case "webdav":
		c, err := s.webdav(l)
		if err != nil {
			return nil, err
		}
		return c.rangeFile(ctx, loc.Key, loc.Size)
	case "s3":
		c, err := s.s3(l)
		if err != nil {
			return nil, err
		}
		info, err := c.StatObject(ctx, l.Bucket, objectKey(l, loc.Key), minio.StatObjectOptions{})
		if err != nil || info.Size != loc.Size {
			return nil, errors.New("远端录像大小发生变化")
		}
		options := minio.GetObjectOptions{}
		if info.ETag != "" {
			if err = options.SetMatchETag(info.ETag); err != nil {
				return nil, errors.New("远端录像标识无效")
			}
		}
		return c.GetObject(ctx, l.Bucket, objectKey(l, loc.Key), options)
	case "smb":
		reader, err := s.readSMB(ctx, l, loc.Key)
		if err != nil {
			return nil, err
		}
		f := reader.(*smbReader)
		info, err := f.ReadCloser.(interface{ Stat() (os.FileInfo, error) }).Stat()
		if err != nil || info.Size() != loc.Size {
			f.Close()
			return nil, errors.New("远端录像大小发生变化")
		}
		return smbReplayObject{f}, nil
	}
	return nil, errRangeUnsupported
}

// A small per-playback chunk cache avoids repeated probe/seek downloads. It
// never marks partial bytes as a complete SHA-256 verified cache file.
type replayReader struct {
	ctx       context.Context
	object    replayObject
	size, pos int64
	mu        sync.Mutex
	chunks    map[int64][]byte
	order     []int64
}

const replayChunkSize int64 = 256 << 10
const replayChunkCount = 32

func (f *replayReader) Read(p []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if f.pos >= f.size {
		return 0, io.EOF
	}
	index := f.pos / replayChunkSize
	f.mu.Lock()
	defer f.mu.Unlock()
	chunk, ok := f.chunks[index]
	if !ok {
		chunk = make([]byte, int(min(replayChunkSize, f.size-index*replayChunkSize)))
		n, err := f.object.ReadAt(chunk, index*replayChunkSize)
		if n != len(chunk) {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		if err != nil && err != io.EOF {
			return 0, err
		}
		if len(f.order) >= replayChunkCount {
			delete(f.chunks, f.order[0])
			f.order = f.order[1:]
		}
		f.chunks[index] = chunk
		f.order = append(f.order, index)
	}
	offset := f.pos - index*replayChunkSize
	n := copy(p, chunk[offset:])
	f.pos += int64(n)
	return n, nil
}
func (f *replayReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += f.pos
	case io.SeekEnd:
		offset += f.size
	default:
		return f.pos, errors.New("无效读取位置")
	}
	if offset < 0 {
		return f.pos, errors.New("无效读取位置")
	}
	f.pos = offset
	return offset, nil
}

// FFmpeg sees only an ephemeral authenticated loopback URL. Cloud credentials
// and signed URLs never appear in process arguments, playlists or browser state.
func (s *Server) remoteReplaySource(ctx context.Context, l Library, loc Location) (string, func(), error) {
	readCtx, cancel := context.WithCancel(ctx)
	object, err := s.openReplayObject(readCtx, l, loc)
	if err != nil {
		cancel()
		return "", nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		object.Close()
		cancel()
		return "", nil, errors.New("无法创建回放读取服务")
	}
	token := "/" + uid() + "/recording.mkv"
	file := &replayReader{ctx: readCtx, object: object, size: loc.Size, chunks: map[int64][]byte{}}
	var serving sync.Mutex
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return readCtx }}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != token || (r.Method != "GET" && r.Method != "HEAD") {
			http.NotFound(w, r)
			return
		}
		serving.Lock()
		defer serving.Unlock()
		w.Header().Set("Content-Type", "video/x-matroska")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "recording.mkv", time.Time{}, file)
	})
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	var once sync.Once
	closeSource := func() {
		once.Do(func() {
			cancel()
			_ = server.Close()
			serving.Lock()
			_ = object.Close()
			serving.Unlock()
			<-done
		})
	}
	stop := context.AfterFunc(ctx, closeSource)
	return "http://" + listener.Addr().String() + token, func() { stop(); closeSource() }, nil
}
func (s *Server) replaySource(ctx context.Context, seg Segment) (string, func(), error) {
	locations := append([]Location(nil), seg.Locations...)
	sort.SliceStable(locations, func(i, j int) bool {
		a, _ := s.library(locations[i].LibraryID)
		b, _ := s.library(locations[j].LibraryID)
		return !remoteLibrary(a) && remoteLibrary(b)
	})
	// Verified local copies keep priority; no whole-object cache download on the
	// range path. Servers ignoring Range fall back to the established full cache.
	for _, loc := range locations {
		if !safeKey(loc.Key) || !validDigest(loc.SHA256) || loc.Size <= 0 || loc.State != "verified" {
			continue
		}
		l, err := s.library(loc.LibraryID)
		if err != nil {
			continue
		}
		if remoteLibrary(l) {
			cached := filepath.Join(s.cfg.DataDir, "cache", loc.SHA256+".mkv")
			if info, e := os.Stat(cached); e == nil && info.Size() == loc.Size {
				if name, e := s.materialize(ctx, loc); e == nil {
					return name, func() {}, nil
				}
			}
			name, closeSource, err := s.remoteReplaySource(ctx, l, loc)
			if err == nil {
				return name, closeSource, nil
			}
			if !errors.Is(err, errRangeUnsupported) {
				continue
			}
		}
		if name, err := s.materialize(ctx, loc); err == nil {
			return name, func() {}, nil
		}
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	return "", nil, errors.New("录像副本暂时不可用")
}
func replayInputArgs(name string) []string {
	if strings.HasPrefix(name, "http://127.0.0.1:") {
		return []string{"-rw_timeout", "30000000", "-multiple_requests", "1", "-protocol_whitelist", "http,tcp", "-f", "matroska"}
	}
	return nil
}
func hlsReplay(j Job) bool {
	return j.Kind == "replay" && path.Base(j.Artifact) == "index.m3u8" && (j.PlaybackMode == "native" || j.PlaybackMode == "stream")
}
