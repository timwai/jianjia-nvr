package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type manifest struct {
	Version  int      `json:"version"`
	Segment  Segment  `json:"segment"`
	Location Location `json:"location"`
}

func safeKey(key string) bool {
	return key != "" && len(key) < 1024 && !strings.ContainsAny(key, "\\\x00") && !strings.HasPrefix(key, "/") && path.Clean(key) == key && key != "." && key != ".." && !strings.HasPrefix(key, "../")
}
func within(root, name string) bool {
	rel, e := filepath.Rel(root, name)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
func (s *Server) validateLibrary(l *Library) error {
	if validateID(l.ID) != nil || strings.TrimSpace(l.Name) == "" {
		return errors.New("请填写有效的名称")
	}
	if l.RetentionDays < 0 || l.QuotaBytes < 0 {
		return errors.New("容量和保留天数不能为负数")
	}
	if l.Type == "s3" {
		u, e := url.Parse(l.Endpoint)
		if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || (u.Path != "" && u.Path != "/") {
			return errors.New("对象存储地址应为 http(s)://主机:端口")
		}
		l.Endpoint = strings.TrimSuffix(l.Endpoint, "/")
		if len(l.Bucket) < 3 || strings.ContainsAny(l.Bucket, "/\\ \x00") {
			return errors.New("请填写有效的存储桶")
		}
		l.Prefix = strings.Trim(l.Prefix, "/")
		if l.Prefix == "" {
			l.Prefix = "jianjia/" + l.ID
		}
		if !safeKey(l.Prefix) {
			return errors.New("对象前缀无效")
		}
		if _, ok := s.cfg.Credentials[l.CredentialRef]; !ok {
			return errors.New("配置中找不到此凭据引用")
		}
		libs, e := readAll[Library](s.store, "libraries")
		if e != nil {
			return e
		}
		for _, other := range libs {
			if other.ID != l.ID && other.Type == "s3" && other.Endpoint == l.Endpoint && other.Bucket == l.Bucket && (strings.HasPrefix(other.Prefix+"/", l.Prefix+"/") || strings.HasPrefix(l.Prefix+"/", other.Prefix+"/")) {
				return errors.New("同一存储桶中的录像库前缀不能重叠")
			}
		}
		l.Path = ""
		l.State = "unchecked"
		return nil
	}
	if l.Type != "local" && l.Type != "mount" && l.Type != "external" {
		return errors.New("不支持的存储库类型")
	}
	if !filepath.IsAbs(l.Path) {
		return errors.New("录像目录必须使用绝对路径")
	}
	p, e := filepath.EvalSymlinks(l.Path)
	if e != nil {
		return errors.New("目录不存在，请先在允许的目录下创建")
	}
	allowed := false
	for _, r := range s.cfg.LibraryRoots {
		a, e := filepath.Abs(r)
		if e != nil {
			continue
		}
		a, e = filepath.EvalSymlinks(a)
		if e == nil && within(a, p) && p != a {
			allowed = true
		}
	}
	if !allowed {
		return errors.New("目录必须位于 platform.library_roots 允许的根目录之下")
	}
	// Runtime databases, credentials and cache must never be exposed as a library.
	if within(s.cfg.DataDir, p) && !within(filepath.Join(s.cfg.DataDir, "libraries"), p) {
		return errors.New("不能将平台运行目录用作录像库")
	}
	libs, e := readAll[Library](s.store, "libraries")
	if e != nil {
		return e
	}
	for _, other := range libs {
		if other.ID != l.ID && other.Type != "s3" && (within(other.Path, p) || within(p, other.Path)) {
			return errors.New("录像库目录不能重叠")
		}
	}
	l.Path = p
	root, e := os.OpenRoot(p)
	if e != nil {
		return e
	}
	defer root.Close()
	marker, e := root.Open(".jianjia-library.json")
	if e == nil {
		var v struct{ ID, Identity string }
		e = json.NewDecoder(marker).Decode(&v)
		marker.Close()
		if e != nil || v.ID != l.ID || l.Identity != "" && v.Identity != l.Identity {
			return errors.New("目录属于其他录像库，或挂载身份发生变化")
		}
		l.Identity = v.Identity
	} else if errors.Is(e, fs.ErrNotExist) {
		if l.Identity != "" {
			return errors.New("录像库身份标记丢失，请检查挂载")
		}
		if !l.Writable {
			return errors.New("首次添加录像库需要写入身份标记")
		}
		l.Identity = uid()
		b, _ := json.Marshal(map[string]string{"ID": l.ID, "Identity": l.Identity})
		f, e := root.OpenFile(".jianjia-library.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		_, e = f.Write(b)
		f.Close()
		if e != nil {
			return e
		}
	} else {
		return e
	}
	l.State = "ready"
	return nil
}
func (s *Server) localRoot(l Library) (*os.Root, error) {
	if !s.allowedPath(l.Path) {
		return nil, errors.New("录像目录不在允许的根目录内")
	}
	root, e := os.OpenRoot(l.Path)
	if e != nil {
		return nil, errors.New("录像目录不可用")
	}
	f, e := root.Open(".jianjia-library.json")
	if e != nil {
		root.Close()
		return nil, errors.New("录像库挂载身份无法确认")
	}
	var v struct{ ID, Identity string }
	e = json.NewDecoder(f).Decode(&v)
	f.Close()
	if e != nil || v.ID != l.ID || v.Identity != l.Identity {
		root.Close()
		return nil, errors.New("录像库挂载身份已变化")
	}
	return root, nil
}
func (s *Server) s3(l Library) (*minio.Client, error) {
	u, e := url.Parse(l.Endpoint)
	if e != nil {
		return nil, e
	}
	c, ok := s.cfg.Credentials[l.CredentialRef]
	if !ok {
		return nil, errors.New("对象存储凭据不可用")
	}
	lookup := minio.BucketLookupAuto
	if l.PathStyle {
		lookup = minio.BucketLookupPath
	}
	return minio.New(u.Host, &minio.Options{Creds: credentials.NewStaticV4(c.AccessKey, c.SecretKey, c.SessionToken), Secure: u.Scheme == "https", Region: l.Region, BucketLookup: lookup, MaxRetries: 2, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 20 * time.Second}})
}
func objectKey(l Library, key string) string { return strings.TrimSuffix(l.Prefix, "/") + "/" + key }
func (s *Server) readObject(ctx context.Context, l Library, key string) (io.ReadCloser, error) {
	if !safeKey(key) {
		return nil, errors.New("无效文件路径")
	}
	if l.Type == "s3" {
		c, e := s.s3(l)
		if e != nil {
			return nil, e
		}
		o, e := c.GetObject(ctx, l.Bucket, objectKey(l, key), minio.GetObjectOptions{})
		if e != nil {
			return nil, e
		}
		if _, e = o.Stat(); e != nil {
			o.Close()
			return nil, e
		}
		return o, nil
	}
	root, e := s.localRoot(l)
	if e != nil {
		return nil, e
	}
	f, e := root.Open(key)
	root.Close()
	return f, e
}
func (s *Server) writeObject(ctx context.Context, l Library, key string, r io.Reader, size int64, sha string) error {
	if !l.Writable {
		return errors.New("目标库为只读")
	}
	if !safeKey(key) {
		return errors.New("无效文件路径")
	}
	if l.Type == "s3" {
		c, e := s.s3(l)
		if e != nil {
			return e
		}
		_, e = c.PutObject(ctx, l.Bucket, objectKey(l, key), r, size, minio.PutObjectOptions{ContentType: "application/octet-stream", UserMetadata: map[string]string{"sha256": sha}})
		return e
	}
	root, e := s.localRoot(l)
	if e != nil {
		return e
	}
	defer root.Close()
	if e = root.MkdirAll(path.Dir(key), 0700); e != nil {
		return e
	}
	tmp := key + ".writing-" + uid()
	defer root.Remove(tmp)
	f, e := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	n, e := io.Copy(f, r)
	if e == nil && n != size {
		e = io.ErrUnexpectedEOF
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return root.Rename(tmp, key)
}
func (s *Server) deleteObject(ctx context.Context, l Library, key string) error {
	if !safeKey(key) || !l.Writable {
		return errors.New("禁止删除此文件")
	}
	if l.Type == "s3" {
		c, e := s.s3(l)
		if e != nil {
			return e
		}
		return c.RemoveObject(ctx, l.Bucket, objectKey(l, key), minio.RemoveObjectOptions{})
	}
	root, e := s.localRoot(l)
	if e != nil {
		return e
	}
	defer root.Close()
	return root.Remove(key)
}
func (s *Server) verifyObject(ctx context.Context, l Library, key string, size int64, sha string) error {
	f, e := s.readObject(ctx, l, key)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, size+1))
	if e != nil {
		return e
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != sha {
		return errors.New("文件大小或 SHA-256 校验不一致")
	}
	return nil
}
func hashFile(name string) (int64, string, error) {
	f, e := os.Open(name)
	if e != nil {
		return 0, "", e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	return n, hex.EncodeToString(h.Sum(nil)), e
}
func (s *Server) libraryUsed(id string) int64 {
	var n int64
	_ = s.store.db.QueryRow("SELECT COALESCE(SUM(json_extract(data,'$.size')),0) FROM locations WHERE library=?", id).Scan(&n)
	return n
}
func (s *Server) saveCopy(ctx context.Context, seg Segment, l Library, key, filename string) (Location, error) {
	n, sha, e := hashFile(filename)
	if e != nil {
		return Location{}, e
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	loc := Location{ID: stable(l.ID + ":" + key), SegmentID: seg.ID, LibraryID: l.ID, Key: key, Size: n, SHA256: sha, State: "verified"}
	var replaced int64
	if oldSeg, old, e := s.store.location(loc.ID); e == nil {
		if old.SHA256 != sha || old.Size != n || oldSeg.ID != seg.ID {
			return loc, errors.New("目标文件与已有索引冲突")
		}
		if e = s.verifyObject(ctx, l, key, n, sha); e == nil {
			return old, nil
		}
		if ctx.Err() != nil {
			return loc, ctx.Err()
		}
		replaced = old.Size
	}
	if l.QuotaBytes > 0 && s.libraryUsed(l.ID)-replaced+n > l.QuotaBytes {
		return loc, errors.New("录像库配额不足")
	}
	if l.Type != "s3" {
		if free, e := freeSpace(l.Path); e == nil && free < uint64(n)+(128<<20) {
			return loc, errors.New("存储卷空间不足，已保留本地暂存")
		}
	}
	f, e := os.Open(filename)
	if e != nil {
		return loc, e
	}
	e = s.writeObject(ctx, l, key, f, n, sha)
	f.Close()
	if e != nil {
		return loc, e
	}
	if e = s.verifyObject(ctx, l, key, n, sha); e != nil {
		return loc, e
	}
	seg.Locations = nil
	b, _ := json.Marshal(manifest{Version: 1, Segment: seg, Location: loc})
	if e = s.writeObject(ctx, l, key+".meta.json", bytes.NewReader(b), int64(len(b)), ""); e != nil {
		return loc, e
	}
	return loc, s.store.saveSegment(seg, loc)
}
func (s *Server) checkLibrary(ctx context.Context, l Library) error {
	if l.Type == "s3" {
		c, e := s.s3(l)
		if e != nil {
			return errors.New("对象存储凭据或地址无效")
		}
		exists, e := c.BucketExists(ctx, l.Bucket)
		if e != nil || !exists {
			return errors.New("无法访问对象存储桶")
		}
	} else {
		r, e := s.localRoot(l)
		if e != nil {
			return e
		}
		r.Close()
	}
	if !l.Writable {
		return nil
	}
	if l.Type != "s3" {
		if free, e := freeSpace(l.Path); e == nil && free < 128<<20 {
			return errors.New("存储卷可用空间不足 128 MB")
		}
	}
	key := ".checks/" + uid()
	b := []byte("jianjia-storage-check")
	h := sha256.Sum256(b)
	if e := s.writeObject(ctx, l, key, bytes.NewReader(b), int64(len(b)), hex.EncodeToString(h[:])); e != nil {
		return errors.New("录像库写入检测失败")
	}
	defer s.deleteObject(ctx, l, key)
	if e := s.verifyObject(ctx, l, key, int64(len(b)), hex.EncodeToString(h[:])); e != nil {
		return errors.New("录像库读取校验失败")
	}
	return nil
}
func (s *Server) manifestKeys(ctx context.Context, l Library, visit func(string) error) error {
	if l.Type == "s3" {
		c, e := s.s3(l)
		if e != nil {
			return e
		}
		listCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		for o := range c.ListObjects(listCtx, l.Bucket, minio.ListObjectsOptions{Prefix: objectKey(l, ""), Recursive: true}) {
			if o.Err != nil {
				return o.Err
			}
			key := strings.TrimPrefix(o.Key, objectKey(l, ""))
			if strings.HasSuffix(key, ".meta.json") {
				if e = visit(key); e != nil {
					return e
				}
			}
		}
		return nil
	}
	root, e := s.localRoot(l)
	if e != nil {
		return e
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(key string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !d.IsDir() && d.Type()&os.ModeSymlink == 0 && strings.HasSuffix(key, ".meta.json") {
			return visit(key)
		}
		return nil
	})
}
func (s *Server) reindex(ctx context.Context, l Library) error {
	return s.manifestKeys(ctx, l, func(key string) error {
		f, e := s.readObject(ctx, l, key)
		if e != nil {
			return e
		}
		var m manifest
		e = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&m)
		f.Close()
		if e != nil || m.Version != 1 || !safeKey(m.Location.Key) || key != m.Location.Key+".meta.json" || validateID(m.Segment.ID) != nil || validateID(m.Segment.ChannelID) != nil || !m.Segment.End.After(m.Segment.Start) || m.Location.Size <= 0 || len(m.Location.SHA256) != 64 {
			return fmt.Errorf("录像清单无效：%s", key)
		}
		// Destination identity comes from this installation, never from an untrusted manifest.
		m.Location.LibraryID = l.ID
		m.Location.ID = stable(l.ID + ":" + m.Location.Key)
		m.Location.SegmentID = m.Segment.ID
		m.Location.State = "verified"
		if e = s.verifyObject(ctx, l, m.Location.Key, m.Location.Size, m.Location.SHA256); e != nil {
			return fmt.Errorf("录像校验失败：%s", m.Location.Key)
		}
		return s.store.saveSegment(m.Segment, m.Location)
	})
}
