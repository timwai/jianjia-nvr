package platform

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
)

type recoveryBundle struct {
	Version          int              `json:"version"`
	Created          time.Time        `json:"created"`
	Libraries        []Library        `json:"libraries"`
	Channels         []Channel        `json:"channels"`
	Policies         []Policy         `json:"policies"`
	BackupPolicies   []BackupPolicy   `json:"backup_policies"`
	Settings         Settings         `json:"settings"`
	Segments         []Segment        `json:"segments"`
	ExpectedRevision string           `json:"expected_revision,omitempty"`
	Bookmarks        []Bookmark       `json:"bookmarks"`
	DeviceOverrides  []deviceOverride `json:"device_overrides,omitempty"`
}
type recoveryPreview struct {
	ID             string    `json:"id"`
	Created        time.Time `json:"created"`
	Libraries      int       `json:"libraries"`
	Channels       int       `json:"channels"`
	Segments       int       `json:"segments"`
	Warnings       []string  `json:"warnings"`
	LibraryDetails []Library `json:"library_details"`
	ChannelDetails []Channel `json:"channel_details"`
}

func bundleFromStore(st *Store) (recoveryBundle, error) {
	b := recoveryBundle{Version: 1, Created: time.Now().UTC()}
	var e error
	if b.DeviceOverrides, e = readAll[deviceOverride](st, "device_overrides"); e != nil {
		return b, e
	}
	if b.Libraries, e = readAll[Library](st, "libraries"); e != nil {
		return b, e
	}
	if b.Channels, e = readAll[Channel](st, "channels"); e != nil {
		return b, e
	}
	if b.Policies, e = readAll[Policy](st, "policies"); e != nil {
		return b, e
	}
	if b.BackupPolicies, e = readAll[BackupPolicy](st, "backup_policies"); e != nil {
		return b, e
	}
	_ = st.get("settings", "main", &b.Settings)
	if b.Bookmarks, e = readAll[Bookmark](st, "bookmarks"); e != nil {
		return b, e
	}
	rows, e := st.db.Query("SELECT data FROM segments ORDER BY start")
	if e != nil {
		return b, e
	}
	for rows.Next() {
		var raw []byte
		var seg Segment
		if e = rows.Scan(&raw); e != nil {
			break
		}
		if e = json.Unmarshal(raw, &seg); e != nil {
			break
		}
		b.Segments = append(b.Segments, seg)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return b, e
	}
	locations := map[string][]Location{}
	rows, e = st.db.Query("SELECT data FROM locations")
	if e != nil {
		return b, e
	}
	for rows.Next() {
		var raw []byte
		var loc Location
		if e = rows.Scan(&raw); e != nil {
			break
		}
		if e = json.Unmarshal(raw, &loc); e != nil {
			break
		}
		locations[loc.SegmentID] = append(locations[loc.SegmentID], loc)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	for i := range b.Segments {
		b.Segments[i].Locations = locations[b.Segments[i].ID]
	}
	return b, e
}
func (s *Server) createSnapshot(ctx context.Context, j *Job) error {
	dir := filepath.Join(s.cfg.DataDir, "recovery")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	filename := filepath.Join(dir, j.ID+".zip")
	if !completeSnapshot(filename) {
		var pages, pageSize int64
		if e := s.store.db.QueryRow("PRAGMA page_count").Scan(&pages); e != nil {
			return e
		}
		if e := s.store.db.QueryRow("PRAGMA page_size").Scan(&pageSize); e != nil {
			return e
		}
		if e := s.cacheBudget(2 * pages * pageSize); e != nil {
			return e
		}
		if e := s.writeSnapshot(ctx, j, dir, filename); e != nil {
			return e
		}
	}
	j.Artifact = filename
	if j.Target != "" {
		s.mutationMu.Lock()
		defer s.mutationMu.Unlock()
		l, e := s.library(j.Target)
		if e != nil {
			return errors.New("备份目标库不存在")
		}
		n, sha, e := hashFile(filename)
		if e != nil {
			return e
		}
		r, e := os.Open(filename)
		if e != nil {
			return e
		}
		key := ".backups/" + j.ID + ".zip"
		e = s.writeObject(ctx, l, key, r, n, sha)
		r.Close()
		if e == nil {
			e = s.verifyObject(ctx, l, key, n, sha)
		}
		if e != nil {
			return errors.New("元数据备份上传失败，本地备份文件已保留")
		}
	}
	return nil
}

// Keep a successfully generated recovery point stable while retrying an upload.
func completeSnapshot(filename string) bool {
	z, e := zip.OpenReader(filename)
	if e != nil {
		return false
	}
	defer z.Close()
	seen := map[string]bool{}
	for _, entry := range z.File {
		if (entry.Name != "recovery.json" && entry.Name != "platform.db") || seen[entry.Name] {
			return false
		}
		r, e := entry.Open()
		if e != nil {
			return false
		}
		_, e = io.Copy(io.Discard, r)
		r.Close()
		if e != nil {
			return false
		}
		seen[entry.Name] = true
	}
	return seen["recovery.json"] && seen["platform.db"]
}
func (s *Server) writeSnapshot(ctx context.Context, j *Job, dir, filename string) error {
	dbname := filepath.Join(dir, j.ID+".snapshot.db")
	_ = os.Remove(dbname) // An interrupted VACUUM can leave an incomplete temporary database.
	defer os.Remove(dbname)
	if e := s.store.snapshot(ctx, dbname); e != nil {
		return errors.New("数据库一致性快照失败")
	}
	_ = os.Chmod(dbname, 0600)
	db, e := sql.Open("sqlite", "file:"+filepath.ToSlash(dbname)+"?mode=ro")
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	bundle, e := bundleFromStore(&Store{db: db})
	db.Close()
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(dir, ".snapshot-*.writing")
	if e != nil {
		return e
	}
	tempName := tmp.Name()
	defer os.Remove(tempName)
	if e = tmp.Chmod(0600); e != nil {
		tmp.Close()
		return e
	}
	f := tmp
	z := zip.NewWriter(f)
	meta, e := z.Create("recovery.json")
	if e == nil {
		e = json.NewEncoder(meta).Encode(bundle)
	}
	if e == nil {
		var entry io.Writer
		entry, e = z.Create("platform.db")
		if e == nil {
			var data *os.File
			data, e = os.Open(dbname)
			if e == nil {
				_, e = io.Copy(entry, data)
				data.Close()
			}
		}
	}
	ze := z.Close()
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ze != nil {
		return ze
	}
	if ce != nil {
		return ce
	}
	return os.Rename(tempName, filename)
}
func (s *Server) stageRecovery(reader io.Reader) (recoveryPreview, error) {
	var preview recoveryPreview
	dir := filepath.Join(s.cfg.DataDir, "recovery")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return preview, e
	}
	id := uid()
	filename := filepath.Join(dir, id+".upload")
	defer os.Remove(filename)
	f, e := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return preview, e
	}
	defer f.Close()
	n, e := io.Copy(f, io.LimitReader(reader, (64<<20)+1))
	if e != nil || n > 64<<20 {
		return preview, errors.New("恢复包超过 64 MB 限制")
	}
	z, e := zip.NewReader(f, n)
	if e != nil {
		return preview, errors.New("请上传平台导出的 ZIP 恢复包")
	}
	var bundle recoveryBundle
	found := false
	for _, entry := range z.File {
		if entry.Name != "recovery.json" {
			continue
		}
		if found || entry.UncompressedSize64 > 128<<20 {
			return preview, errors.New("恢复包内容无效")
		}
		r, e := entry.Open()
		if e != nil {
			return preview, e
		}
		dec := json.NewDecoder(io.LimitReader(r, 128<<20))
		dec.DisallowUnknownFields()
		e = dec.Decode(&bundle)
		if e == nil {
			var extra any
			if tail := dec.Decode(&extra); tail != io.EOF {
				e = errors.New("恢复清单含有额外数据或校验失败")
			}
		}
		r.Close()
		if e != nil {
			return preview, errors.New("无法读取恢复包清单")
		}
		found = true
	}
	if !found || bundle.Version != 1 {
		return preview, errors.New("恢复包版本不受支持")
	}
	if e = validateBundle(bundle); e != nil {
		return preview, e
	}
	preview = recoveryPreview{ID: id, Created: bundle.Created, Libraries: len(bundle.Libraries), Channels: len(bundle.Channels), Segments: len(bundle.Segments), Warnings: []string{"恢复后录像和备份策略均暂停，存储库保持只读；确认目录后再启用写入", "小米授权和存储密码、密钥不在备份中；存储凭据可在录像库页面重新填写"}}
	preview.LibraryDetails = append([]Library{}, bundle.Libraries...)
	for i := range preview.LibraryDetails {
		preview.LibraryDetails[i].Identity = ""
	}
	preview.ChannelDetails = bundle.Channels
	current := map[string]bool{}
	for _, c := range s.channels {
		current[c.ID] = true
	}
	for _, c := range bundle.Channels {
		if !current[c.ID] {
			preview.Warnings = append(preview.Warnings, "摄像头 "+c.Name+" 尚未在本机配置，录像索引仍可恢复")
		}
	}
	for _, l := range bundle.Libraries {
		if !remoteLibrary(l) && !s.allowedPath(l.Path) {
			preview.Warnings = append(preview.Warnings, "录像库 "+l.Name+" 需要重新关联允许的目录")
		}
		if remoteLibrary(l) {
			if _, err := s.storageCredential(l); err != nil {
				preview.Warnings = append(preview.Warnings, "录像库 "+l.Name+" 缺少凭据，请在录像库页面重新填写")
			}
		}
	}
	bundle.ExpectedRevision = s.configRevision()
	if e = atomicJSON(filepath.Join(dir, id+".json"), bundle); e != nil {
		return preview, e
	}
	return preview, nil
}
func validateBundle(b recoveryBundle) error {
	if b.Version != 1 || len(b.Libraries) > 100 || len(b.Channels) > 10000 || len(b.DeviceOverrides) > 10000 || len(b.Segments) > 1000000 {
		return errors.New("恢复清单规模或版本无效")
	}
	libs := map[string]bool{}
	devices := map[string]bool{}
	for _, v := range b.DeviceOverrides {
		if validateID(v.ID) != nil || devices[v.ID] || len([]rune(v.Name)) > 80 {
			return errors.New("恢复包中的设备管理设置无效")
		}
		devices[v.ID] = true
	}
	for _, mark := range b.Bookmarks {
		if validateID(mark.ID) != nil || validateID(mark.ChannelID) != nil || strings.TrimSpace(mark.Title) == "" || len(mark.Title) > 200 || !mark.End.After(mark.Start) {
			return errors.New("恢复包中的录像标记无效")
		}
	}
	for _, c := range b.Channels {
		if validateID(c.ID) != nil || len([]rune(c.Name)) > 200 {
			return errors.New("恢复包中的摄像头无效")
		}
		for _, source := range c.Sources {
			if !validSource(source) {
				return errors.New("恢复包中的摄像头连接配置无效")
			}
		}
	}
	for _, l := range b.Libraries {
		if validateID(l.ID) != nil || libs[l.ID] || strings.TrimSpace(l.Name) == "" || len(l.Name) > 200 || l.RetentionDays < 0 || l.RetentionDays > 36500 || l.QuotaBytes < 0 || (l.Type != "local" && l.Type != "mount" && l.Type != "external" && l.Type != "s3" && l.Type != "webdav" && l.Type != "smb") {
			return errors.New("恢复包中的录像库配置无效")
		}
		if l.Type == "s3" {
			u, e := url.Parse(l.Endpoint)
			if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || (u.Scheme != "http" && u.Scheme != "https") || !safeKey(l.Prefix) || strings.ContainsAny(l.Bucket, "/\\ \x00") {
				return errors.New("恢复包中的对象库地址无效")
			}
		}
		if l.Type == "smb" && !validSMBLocation(l) {
			return errors.New("恢复包中的 SMB 地址无效")
		}
		if l.Type == "webdav" {
			if _, err := webdavEndpoint(l.Endpoint); err != nil || !safeKey(l.Prefix) || !validWebDAVWriteMode(l.WebDAVWriteMode) {
				return errors.New("恢复包中的 WebDAV 地址无效")
			}
		}
		libs[l.ID] = true
	}
	segs := map[string]bool{}
	locations := map[string]bool{}
	keys := map[string]bool{}
	for _, seg := range b.Segments {
		if validateID(seg.ID) != nil || validateID(seg.ChannelID) != nil || segs[seg.ID] || !seg.End.After(seg.Start) {
			return errors.New("恢复包中的分片索引无效")
		}
		segs[seg.ID] = true
		for _, loc := range seg.Locations {
			key := loc.LibraryID + ":" + loc.Key
			if validateID(loc.ID) != nil || !libs[loc.LibraryID] || loc.SegmentID != seg.ID || !safeKey(loc.Key) || loc.Size < 1 || !validDigest(loc.SHA256) || locations[loc.ID] || keys[key] {
				return errors.New("恢复包中的文件位置无效")
			}
			locations[loc.ID] = true
			keys[key] = true
		}
	}
	for _, p := range b.Policies {
		if validateID(p.ID) != nil || !libs[p.LibraryID] {
			return errors.New("恢复包中的录像策略无效")
		}
	}
	for _, p := range b.BackupPolicies {
		if validateID(p.ID) != nil || !libs[p.Target] || p.Source != "" && !libs[p.Source] || p.IntervalHours < 1 || p.IntervalHours > 168 || p.Source == p.Target {
			return errors.New("恢复包中的备份策略无效")
		}
	}
	return nil
}
func (s *Server) allowedPath(p string) bool {
	if p == "" || !filepath.IsAbs(p) {
		return false
	}
	p, e := filepath.EvalSymlinks(p)
	if e != nil {
		return false
	}
	for _, r := range s.cfg.LibraryRoots {
		a, e := filepath.Abs(r)
		if e != nil {
			continue
		}
		a, e = filepath.EvalSymlinks(a)
		if e == nil && p != a && within(a, p) {
			return !within(p, s.cfg.DataDir) && (!within(s.cfg.DataDir, p) || within(filepath.Join(s.cfg.DataDir, "libraries"), p))
		}
	}
	return false
}
func (s *Server) applyRecovery(id string) (string, error) {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if validateID(id) != nil {
		return "", errors.New("无效的恢复预览")
	}
	filename := filepath.Join(s.cfg.DataDir, "recovery", id+".json")
	info, e := os.Stat(filename)
	if e != nil || time.Since(info.ModTime()) > 24*time.Hour {
		return "", errors.New("恢复预览已过期，请重新上传")
	}
	raw, e := os.ReadFile(filename)
	if e != nil {
		return "", e
	}
	var b recoveryBundle
	if json.Unmarshal(raw, &b) != nil || validateBundle(b) != nil {
		return "", errors.New("恢复清单无效")
	}
	if b.ExpectedRevision != "" && b.ExpectedRevision != s.configRevision() {
		return "", errors.New("预览后配置已变化，请重新上传并确认恢复预览")
	}
	s.jobsMu.Lock()
	busy := len(s.activeJobs) > 0
	s.jobsMu.Unlock()
	if busy {
		return "", errors.New("请等待运行中的任务完成后恢复")
	}
	// Pause first so a failed import also leaves the old installation in a safe state.
	old, _ := readAll[Policy](s.store, "policies")
	for _, p := range old {
		p.Enabled = false
		_ = s.store.put("policies", p.ID, p)
	}
	s.runMu.Lock()
	var waits []chan struct{}
	for id, cancel := range s.runs {
		cancel()
		waits = append(waits, s.runDone[id])
	}
	s.runMu.Unlock()
	for _, done := range waits {
		if done != nil {
			<-done
		}
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	previous, e := bundleFromStore(s.store)
	if e != nil {
		return "", e
	}
	rollback := uid()
	if e = atomicJSON(filepath.Join(s.cfg.DataDir, "recovery", rollback+".json"), previous); e != nil {
		return "", e
	}
	tx, e := s.store.db.Begin()
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	for _, q := range []string{"DELETE FROM locations", "DELETE FROM segments", "DELETE FROM records WHERE kind IN ('libraries','policies','backup_policies','settings','bookmarks','restored_channels','channels','device_overrides')"} {
		if _, e = tx.Exec(q); e != nil {
			return "", e
		}
	}
	put := func(kind, id string, v any) error {
		raw, e := json.Marshal(v)
		if e != nil {
			return e
		}
		_, e = tx.Exec("INSERT INTO records(kind,id,data) VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET data=excluded.data", kind, id, raw)
		return e
	}
	for _, v := range b.DeviceOverrides {
		if e = put("device_overrides", v.ID, v); e != nil {
			return "", e
		}
	}
	for _, l := range b.Libraries {
		l.State = "unchecked"
		l.Writable = false
		if !remoteLibrary(l) && !s.allowedPath(l.Path) {
			l.Path = ""
			l.State = "needs_relink"
			l.Writable = false
		}
		if e = put("libraries", l.ID, l); e != nil {
			return "", e
		}
	}
	for _, p := range b.Policies {
		p.Enabled = false
		if e = put("policies", p.ID, p); e != nil {
			return "", e
		}
	}
	for _, p := range b.BackupPolicies {
		p.Enabled = false
		if e = put("backup_policies", p.ID, p); e != nil {
			return "", e
		}
	}
	if e = put("settings", "main", b.Settings); e != nil {
		return "", e
	}
	for _, mark := range b.Bookmarks {
		if e = put("bookmarks", mark.ID, mark); e != nil {
			return "", e
		}
	}
	for _, c := range b.Channels {
		if e = put("restored_channels", c.ID, c); e != nil {
			return "", e
		}
		if e = put("channels", c.ID, c); e != nil {
			return "", e
		}
	}
	for _, seg := range b.Segments {
		locs := seg.Locations
		seg.Locations = nil
		raw, _ := json.Marshal(seg)
		if _, e = tx.Exec("INSERT INTO segments(id,channel,start,end,data) VALUES(?,?,?,?,?)", seg.ID, seg.ChannelID, seg.Start.UTC().Format(indexTimeFormat), seg.End.UTC().Format(indexTimeFormat), raw); e != nil {
			return "", e
		}
		for _, loc := range locs {
			raw, _ = json.Marshal(loc)
			if _, e = tx.Exec("INSERT INTO locations(id,segment,library,key,data) VALUES(?,?,?,?,?)", loc.ID, loc.SegmentID, loc.LibraryID, loc.Key, raw); e != nil {
				return "", e
			}
		}
	}
	if e = tx.Commit(); e != nil {
		return "", e
	}
	s.restoreChannels(b.Channels)
	previous.ExpectedRevision = s.configRevision()
	if e = atomicJSON(filepath.Join(s.cfg.DataDir, "recovery", rollback+".json"), previous); e != nil {
		return rollback, errors.New("恢复完成，但回滚点版本更新失败")
	}
	jobs, _ := readAll[Job](s.store, "jobs")
	for _, j := range jobs {
		if j.State == "queued" {
			j.State = "interrupted"
			j.Error = "索引已恢复，请检查后手动重试"
			_ = s.store.put("jobs", j.ID, j)
		}
	}
	s.raise("restore", id, "索引恢复已完成，请检查录像库并手动启用策略", "info")
	return rollback, nil
}

func validSource(v SourceConfig) bool {
	switch v.Transport {
	case "", "relay", "lan", "tcp", "udp":
	default:
		return false
	}
	switch v.Quality {
	case "", "0", "1", "2", "3":
	default:
		return false
	}
	if len(v.Name) < 1 || len(v.Name) > 100 || strings.ContainsAny(v.Name, "/?#\\\x00 \t\r\n") || len(v.AccountRef) < 1 || len(v.AccountRef) > 30 || len(v.DID) < 1 || len(v.DID) > 30 || len(v.Model) < 1 || len(v.Model) > 100 {
		return false
	}
	for _, c := range v.AccountRef + v.DID {
		if c < '0' || c > '9' {
			return false
		}
	}
	switch v.Region {
	case "cn", "de", "ru", "sg", "us", "tw", "i2", "tr":
	default:
		return false
	}
	if strings.ContainsAny(v.Host, "/?#@\\\x00 \t\r\n") || len(v.Host) < 1 || len(v.Host) > 255 {
		return false
	}
	return v.Channel == "" || v.Channel == "0" || v.Channel == "1"
}

func (s *Server) configRevision() string {
	libs, _ := readAll[Library](s.store, "libraries")
	for i := range libs {
		libs[i].UsedBytes = 0
		libs[i].State = ""
	}
	policies, _ := readAll[Policy](s.store, "policies")
	channels, _ := readAll[Channel](s.store, "channels")
	devices, _ := readAll[deviceOverride](s.store, "device_overrides")
	backups, _ := readAll[BackupPolicy](s.store, "backup_policies")
	for i := range backups {
		backups[i].LastRun = time.Time{}
	}
	b, _ := json.Marshal(struct {
		Libraries []Library
		Policies  []Policy
		Backups   []BackupPolicy
		Settings  Settings
		Channels  []Channel
		Devices   []deviceOverride
	}{libs, policies, backups, s.settings(), channels, devices})
	return stable(string(b))
}
func sourceURL(v SourceConfig) string {
	q := url.Values{"did": {v.DID}, "model": {v.Model}}
	if v.Transport != "" {
		q.Set("transport", v.Transport)
	}
	if v.Channel != "" {
		q.Set("channel", v.Channel)
	}
	if v.Quality != "" {
		q.Set("quality", v.Quality)
	}
	u := url.URL{Scheme: "xiaomi", User: url.UserPassword(v.AccountRef, v.Region), Host: v.Host, RawQuery: q.Encode()}
	return u.String()
}
func (s *Server) restoreChannels(channels []Channel) {
	desired := map[string][]string{}
	for _, c := range channels {
		for _, v := range c.Sources {
			if validSource(v) {
				raw := sourceURL(v)
				if !slices.Contains(desired[v.Name], raw) {
					desired[v.Name] = append(desired[v.Name], raw)
				}
			}
		}
	}
	current := streams.GetAllSources()
	changed := false
	for name, owned := range s.managedSources {
		if !slices.Equal(owned, desired[name]) {
			if slices.Equal(current[name], owned) {
				streams.Delete(name)
				delete(current, name)
				changed = true
			}
			delete(s.managedSources, name)
		}
	}
	for name, sources := range desired {
		if s.configuredSources[name] || streams.Get(name) != nil {
			continue
		}
		if _, e := streams.New(name, sources...); e == nil {
			s.managedSources[name] = append([]string{}, sources...)
			changed = true
		}
	}
	if !changed && len(channels) == 0 {
		s.applyDeviceOverrides()
		return
	}
	s.channels = discoverChannels()
	for i := range s.channels {
		for _, saved := range channels {
			if saved.ID == s.channels[i].ID && saved.Name != "" {
				s.channels[i].Name = saved.Name
				break
			}
		}
	}
	_, _ = s.store.db.Exec("DELETE FROM records WHERE kind='channels'")
	for _, c := range s.channels {
		s.healthMu.Lock()
		if _, ok := s.health[c.ID]; !ok {
			s.health[c.ID] = Health{ID: c.ID, State: "unknown", Reason: "恢复后待检测"}
		}
		s.healthMu.Unlock()
		_ = s.store.put("channels", c.ID, c)
	}
	s.applyDeviceOverrides()
}
func (s *Server) serveArtifact(w http.ResponseWriter, r *http.Request, id string) {
	var j Job
	if s.store.get("jobs", id, &j) != nil || j.Artifact == "" {
		bad(w, 404, "任务没有可下载的文件")
		return
	}
	if j.Kind == "replay" && j.PlaybackMode == "stream" {
		bad(w, 404, "此任务通过流式回放接口播放")
		return
	}
	if j.State != "completed" && !(j.State == "failed" && j.Kind == "snapshot") {
		bad(w, 409, "文件尚未准备好")
		return
	}
	if !within(s.cfg.DataDir, j.Artifact) {
		bad(w, 403, "文件路径无效")
		return
	}
	f, e := os.Open(j.Artifact)
	if e != nil {
		bad(w, 410, "文件已过期或丢失")
		return
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		bad(w, 500, "无法读取文件")
		return
	}
	name := "录像-" + j.ID + ".mp4"
	if j.Kind == "snapshot" {
		name = "见家恢复包-" + j.ID + ".zip"
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}
