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
	"net"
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
type s3ClientEntry struct {
	key       string
	client    *minio.Client
	transport *http.Transport
}

func safeKey(key string) bool {
	return key != "" && len(key) < 1024 && !strings.ContainsAny(key, "\\\x00") && !strings.HasPrefix(key, "/") && path.Clean(key) == key && key != "." && key != ".." && !strings.HasPrefix(key, "../")
}
func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	decoded, e := hex.DecodeString(value)
	return e == nil && len(decoded) == sha256.Size
}

// Health probes must never write an old copy of the configuration over an edit.
func (s *Server) updateLibraryState(checked Library, state string) (Library, error) {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	current, e := s.library(checked.ID)
	if e != nil {
		return current, e
	}
	before, after := checked, current
	before.State = ""
	after.State = ""
	before.UsedBytes = 0
	after.UsedBytes = 0
	if before != after {
		return current, errors.New("检测期间录像库配置已变化，请重新检测")
	}
	current.State = state
	return current, s.store.put("libraries", current.ID, current)
}
func within(root, name string) bool {
	rel, e := filepath.Rel(root, name)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
func (s *Server) validateLibrary(l *Library) error {
	if validateID(l.ID) != nil || strings.TrimSpace(l.Name) == "" {
		return errors.New("请填写有效的名称")
	}
	if l.RetentionDays < 0 || l.RetentionDays > 36500 || l.QuotaBytes < 0 {
		return errors.New("容量和保留天数不能为负数")
	}
	if l.Type == "webdav" {
		return s.validateWebDAV(l)
	}
	l.WebDAVWriteMode = ""
	if l.Type == "smb" {
		return s.validateSMB(l)
	}
	l.Share, l.Domain = "", ""
	if l.Type == "s3" {
		u, e := url.Parse(l.Endpoint)
		if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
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
		if _, e := s.storageCredential(*l); e != nil && l.AccessKey == "" {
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
	if within(p, s.cfg.DataDir) || (within(s.cfg.DataDir, p) && !within(filepath.Join(s.cfg.DataDir, "libraries"), p)) {
		return errors.New("不能将平台运行目录用作录像库")
	}
	libs, e := readAll[Library](s.store, "libraries")
	if e != nil {
		return e
	}
	for _, other := range libs {
		if other.ID != l.ID && !remoteLibrary(other) && (within(other.Path, p) || within(p, other.Path)) {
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
	c, e := s.storageCredential(l)
	if e != nil {
		return nil, errors.New("对象存储凭据不可用")
	}
	lookup := minio.BucketLookupAuto
	if l.PathStyle {
		lookup = minio.BucketLookupPath
	}
	key := l.Endpoint + "|" + l.Region + "|" + l.CredentialRef + "|" + fmt.Sprint(l.PathStyle)
	secret, _ := json.Marshal(c)
	fingerprint := sha256.Sum256(secret)
	key += "|" + hex.EncodeToString(fingerprint[:])
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	if cached, ok := s.s3Clients[l.ID]; ok {
		if cached.key == key {
			return cached.client, nil
		}
		cached.transport.CloseIdleConnections()
	}
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext, ResponseHeaderTimeout: 20 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConns: 16, MaxIdleConnsPerHost: 8, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true}
	client, e := minio.New(u.Host, &minio.Options{Creds: credentials.NewStaticV4(c.AccessKey, c.SecretKey, c.SessionToken), Secure: u.Scheme == "https", Region: l.Region, BucketLookup: lookup, MaxRetries: 2, Transport: transport})
	if e != nil {
		transport.CloseIdleConnections()
		return nil, e
	}
	if s.s3Clients == nil {
		s.s3Clients = map[string]s3ClientEntry{}
	}
	s.s3Clients[l.ID] = s3ClientEntry{key: key, client: client, transport: transport}
	return client, nil
}
func objectKey(l Library, key string) string { return strings.TrimSuffix(l.Prefix, "/") + "/" + key }
func (s *Server) readObject(ctx context.Context, l Library, key string) (io.ReadCloser, error) {
	if !safeKey(key) {
		return nil, errors.New("无效文件路径")
	}
	if l.Type == "smb" {
		return s.readSMB(ctx, l, key)
	}
	if l.Type == "webdav" {
		c, err := s.webdav(l)
		if err != nil {
			return nil, err
		}
		return c.read(ctx, key)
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
	if l.Type == "smb" {
		return s.writeSMB(ctx, l, key, r, size)
	}
	if l.Type == "webdav" {
		c, err := s.webdav(l)
		if err != nil {
			return err
		}
		if directWebDAV(l) {
			return s.writeWebDAVDirect(ctx, c, l, key, r, size, sha)
		}
		return c.write(ctx, l, key, r, size)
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
	if l.Type == "smb" {
		return s.deleteSMB(ctx, l, key)
	}
	if l.Type == "webdav" {
		c, err := s.webdav(l)
		if err != nil {
			return err
		}
		return c.remove(ctx, key)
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
	err := root.Remove(key)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		for dir := path.Dir(key); dir != "." && dir != "/" && dir != "recordings"; dir = path.Dir(dir) {
			if root.Remove(dir) != nil {
				break
			}
		}
	}
	return err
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
func (s *Server) libraryNeedsSpace(l Library, additional, replaced int64) (bool, bool) {
	quotaExceeded := l.QuotaBytes > 0 && s.libraryUsed(l.ID)-replaced+additional > l.QuotaBytes
	diskLow := false
	if !remoteLibrary(l) {
		need := uint64(128 << 20)
		if additional > 0 {
			need += uint64(additional)
		}
		if free, err := s.freeBytes(l.Path); err == nil && free < need {
			diskLow = true
		}
	}
	return quotaExceeded, diskLow
}

func segmentProtectedByJobs(seg Segment, locID, libraryID string, jobs []Job) bool {
	for _, j := range jobs {
		if j.Kind == "copy" && j.State != "completed" && j.State != "cancelled" && (j.Source == "" || j.Source == libraryID) && (j.ChannelID == "" || j.ChannelID == seg.ChannelID) && (j.Start.IsZero() || seg.End.After(j.Start)) && (j.End.IsZero() || seg.Start.Before(j.End)) {
			return true
		}
		if j.Kind == "replay" && !terminalJob(j.State) && j.Source == locID {
			return true
		}
		if j.Kind == "export" && !terminalJob(j.State) && (j.ChannelID == "" || j.ChannelID == seg.ChannelID) && (j.Start.IsZero() || seg.End.After(j.Start)) && (j.End.IsZero() || seg.Start.Before(j.End)) {
			return true
		}
	}
	return false
}

func (s *Server) pruneOldestDayLocked(ctx context.Context, l Library, upperBound time.Time, excludeLocID string) (string, int, error) {
	current, e := s.library(l.ID)
	if e != nil || !current.Writable {
		return "", 0, nil
	}
	l = current
	jobs, e := readAll[Job](s.store, "jobs")
	if e != nil {
		return "", 0, e
	}
	zone := s.recordingZone()
	var (
		targets   []Location
		dayLabel  string
		cutoff    time.Time
		lastStart string
		lastID    string
	)
	for {
		q := "SELECT s.start,l.id,l.data,s.data FROM locations l JOIN segments s ON s.id=l.segment WHERE l.library=?"
		args := []any{l.ID}
		if !upperBound.IsZero() {
			q += " AND s.start<?"
			args = append(args, upperBound.UTC().Format(indexTimeFormat))
		}
		if !cutoff.IsZero() {
			q += " AND s.start<?"
			args = append(args, cutoff.UTC().Format(indexTimeFormat))
		}
		if lastStart != "" {
			q += " AND (s.start,l.id)>(?,?)"
			args = append(args, lastStart, lastID)
		}
		rows, err := s.store.db.QueryContext(ctx, q+" ORDER BY s.start ASC,l.id ASC LIMIT 200", args...)
		if err != nil {
			return "", 0, err
		}
		count := 0
		stop := false
		for rows.Next() {
			count++
			var rawLoc, rawSeg []byte
			if err = rows.Scan(&lastStart, &lastID, &rawLoc, &rawSeg); err != nil {
				break
			}
			var loc Location
			var seg Segment
			if json.Unmarshal(rawLoc, &loc) != nil || json.Unmarshal(rawSeg, &seg) != nil {
				continue
			}
			if loc.ID == excludeLocID || !safeKey(loc.Key) || segmentProtectedByJobs(seg, loc.ID, l.ID, jobs) {
				continue
			}
			if cutoff.IsZero() {
				localStart := seg.Start.In(zone)
				y, m, d := localStart.Date()
				dayStart := time.Date(y, m, d, 0, 0, 0, 0, localStart.Location())
				cutoff = dayStart.AddDate(0, 0, 1).UTC()
				if !upperBound.IsZero() && upperBound.Before(cutoff) {
					cutoff = upperBound
				}
				dayLabel = dayStart.Format("2006-01-02")
			}
			if !seg.Start.Before(cutoff) {
				stop = true
				break
			}
			targets = append(targets, loc)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return "", 0, err
		}
		if stop || count < 200 {
			break
		}
	}
	if len(targets) == 0 {
		return "", 0, nil
	}
	removed := 0
	for _, loc := range targets {
		if e = s.deleteObject(ctx, l, loc.Key); e != nil && !errors.Is(e, os.ErrNotExist) {
			return dayLabel, removed, e
		}
		if e = s.deleteObject(ctx, l, loc.Key+".meta.json"); e != nil && !errors.Is(e, os.ErrNotExist) {
			return dayLabel, removed, e
		}
		if _, e = s.store.db.Exec("DELETE FROM locations WHERE id=?", loc.ID); e != nil {
			return dayLabel, removed, e
		}
		removed++
	}
	_, _ = s.store.db.Exec("DELETE FROM segments WHERE NOT EXISTS (SELECT 1 FROM locations WHERE locations.segment=segments.id)")
	return dayLabel, removed, nil
}

func (s *Server) ensureLibrarySpaceLocked(ctx context.Context, l Library, additional, replaced int64, upperBound time.Time, excludeLocID string) error {
	quotaExceeded, diskLow := s.libraryNeedsSpace(l, additional, replaced)
	var cleanedDays []string
	totalRemoved := 0
	for quotaExceeded || diskLow {
		day, removed, err := s.pruneOldestDayLocked(ctx, l, upperBound, excludeLocID)
		if err != nil {
			s.raise("retention", l.ID, "空间不足自动清理旧录像失败", "warning")
			break
		}
		if removed == 0 {
			break
		}
		totalRemoved += removed
		if len(cleanedDays) == 0 || cleanedDays[len(cleanedDays)-1] != day {
			cleanedDays = append(cleanedDays, day)
		}
		quotaExceeded, diskLow = s.libraryNeedsSpace(l, additional, replaced)
	}
	if totalRemoved > 0 {
		s.raise("autoprune", l.ID, fmt.Sprintf("录像库「%s」空间不足，已自动清理最早日期（%s）录像共 %d 个分片", l.Name, strings.Join(cleanedDays, "、"), totalRemoved), "info")
	}
	if quotaExceeded {
		return errors.New("录像库配额不足")
	}
	if diskLow {
		return errors.New("存储卷空间不足，已保留本地暂存")
	}
	if totalRemoved > 0 {
		s.resolve("quota", l.ID)
		s.resolve("storage", l.ID)
	}
	return nil
}

func (s *Server) ensureLibrarySpace(ctx context.Context, l Library, additional int64) error {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	current, e := s.library(l.ID)
	if e != nil {
		return e
	}
	return s.ensureLibrarySpaceLocked(ctx, current, additional, 0, time.Now().UTC(), "")
}

func (s *Server) saveCopy(ctx context.Context, seg Segment, l Library, key, filename string) (Location, error) {
	n, sha, e := hashFile(filename)
	if e != nil {
		return Location{}, e
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	current, e := s.library(l.ID)
	if e != nil {
		return Location{}, e
	}
	if !current.Writable {
		return Location{}, errors.New("目标库为只读")
	}
	l = current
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
	if e = s.ensureLibrarySpaceLocked(ctx, l, n, replaced, seg.Start, loc.ID); e != nil {
		return loc, e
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
	// Direct writes already read back the complete object before succeeding.
	if !directWebDAV(l) {
		if e = s.verifyObject(ctx, l, key, n, sha); e != nil {
			return loc, e
		}
	}
	seg.Locations = nil
	b, _ := json.Marshal(manifest{Version: 1, Segment: seg, Location: loc})
	if e = s.writeObject(ctx, l, key+".meta.json", bytes.NewReader(b), int64(len(b)), ""); e != nil {
		return loc, e
	}
	return loc, s.store.saveSegment(seg, loc)
}
func (s *Server) checkLibrary(ctx context.Context, l Library) error {
	if l.Type == "webdav" {
		c, e := s.webdav(l)
		if e != nil {
			return e
		}
		if l.Writable {
			if e = c.ensureRoot(ctx, l); e != nil {
				return e
			}
		}
		if _, e = c.list(ctx, "", "0"); e != nil {
			return e
		}
	} else if l.Type == "smb" {
		c, e := s.smb(ctx, l)
		if e != nil {
			return e
		}
		_, e = c.target("", l.Writable)
		c.Close()
		if e != nil {
			return smbError(ctx, e)
		}
	} else if l.Type == "s3" {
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
	if !remoteLibrary(l) {
		if free, e := s.freeBytes(l.Path); e == nil && free < 128<<20 {
			return errors.New("存储卷可用空间不足 128 MB")
		}
	}
	key := ".checks/" + uid()
	b := []byte("jianjia-storage-check")
	h := sha256.Sum256(b)
	if e := s.writeObject(ctx, l, key, bytes.NewReader(b), int64(len(b)), hex.EncodeToString(h[:])); e != nil {
		if l.Type == "webdav" || l.Type == "smb" {
			return fmt.Errorf("录像库写入检测失败：%w", e)
		}
		return errors.New("录像库写入检测失败")
	}
	if e := s.verifyObject(ctx, l, key, int64(len(b)), hex.EncodeToString(h[:])); e != nil {
		_ = s.deleteObject(ctx, l, key)
		if l.Type == "webdav" || l.Type == "smb" {
			return fmt.Errorf("录像库读取校验失败：%w", e)
		}
		return errors.New("录像库读取校验失败")
	}
	if e := s.deleteObject(ctx, l, key); e != nil {
		if l.Type == "webdav" || l.Type == "smb" {
			return fmt.Errorf("录像库删除检测失败：%w", e)
		}
		return errors.New("录像库删除检测失败")
	}
	return nil
}
func (s *Server) manifestKeys(ctx context.Context, l Library, visit func(string) error) error {
	if l.Type == "smb" {
		return s.smbManifests(ctx, l, visit)
	}
	if l.Type == "webdav" {
		c, e := s.webdav(l)
		if e != nil {
			return e
		}
		return c.manifests(ctx, visit)
	}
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
		if e != nil || m.Version != 1 || !safeKey(m.Location.Key) || key != m.Location.Key+".meta.json" || validateID(m.Segment.ID) != nil || validateID(m.Segment.ChannelID) != nil || !m.Segment.End.After(m.Segment.Start) || m.Location.Size <= 0 || !validDigest(m.Location.SHA256) {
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
