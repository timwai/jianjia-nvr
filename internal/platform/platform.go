package platform

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/rtsp"
	"github.com/AlexxIT/go2rtc/internal/streams"
)

//go:embed ui
var ui embed.FS
var instance *Server

func Shutdown() {
	if instance != nil {
		_ = instance.Close()
	}
}

func platformUIHandler() http.HandlerFunc {
	sub, _ := fs.Sub(ui, "ui")
	files := http.FileServer(http.FS(sub))
	return func(w http.ResponseWriter, r *http.Request) {
		if i := strings.LastIndex(r.URL.Path, "/platform"); i >= 0 {
			r.URL.Path = r.URL.Path[i+len("/platform"):]
		}
		if r.URL.Path == "" {
			r.URL.Path = "/"
		}
		switch r.URL.Path {
		case "/manifest.webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		case "/sw.js", "/", "/index.html":
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}
}

type Credential struct {
	AccessKey    string `yaml:"access_key" json:"access_key,omitempty"`
	SecretKey    string `yaml:"secret_key" json:"secret_key,omitempty"`
	SessionToken string `yaml:"session_token" json:"session_token,omitempty"`
	Username     string `yaml:"username" json:"username,omitempty"`
	Password     string `yaml:"password" json:"password,omitempty"`
}
type Config struct {
	Enabled        bool                  `yaml:"enabled"`
	DataDir        string                `yaml:"data_dir"`
	SegmentSeconds int                   `yaml:"segment_seconds"`
	FFmpeg         string                `yaml:"ffmpeg"`
	FFprobe        string                `yaml:"ffprobe"`
	LibraryRoots   []string              `yaml:"library_roots"`
	CacheBytes     int64                 `yaml:"cache_bytes"`
	Credentials    map[string]Credential `yaml:"credentials"`
}
type Server struct {
	cfg               Config
	store             *Store
	ctx               context.Context
	cancel            context.CancelFunc
	channels          []Channel
	runMu             sync.Mutex
	runs              map[string]context.CancelFunc
	runDone           map[string]chan struct{}
	jobsMu            sync.Mutex
	activeJobs        map[string]bool
	jobCancels        map[string]context.CancelFunc
	jobDone           map[string]chan struct{}
	artifactMu        sync.RWMutex
	healthMu          sync.Mutex
	health            map[string]Health
	wg                sync.WaitGroup
	mutationMu        sync.Mutex
	alertMu           sync.Mutex
	cacheMu           sync.Mutex
	jobQueueMu        sync.Mutex
	backupMu          sync.Mutex
	jobWake           chan struct{}
	controlMu         sync.RWMutex
	unobserve         func()
	configuredSources map[string]bool
	managedSources    map[string][]string
	storageMu         sync.Mutex
	s3Clients         map[string]s3ClientEntry
	webdavClients     map[string]webdavClientEntry
	accounts          *accountStore
	cameraControls    sync.Map
	cameraBackend     cameraControlBackend
	cameraLifecycleMu sync.Mutex
	cameraClosed      bool
	cameraWG          sync.WaitGroup
	freeSpaceFn       func(string) (uint64, error)
}

func Init() {
	var v struct {
		Platform Config `yaml:"platform"`
	}
	app.LoadConfig(&v)
	if !v.Platform.Enabled {
		return
	}
	s, err := NewServer(v.Platform, discoverChannels())
	logger := app.GetLogger("platform")
	if err != nil {
		logger.Error().Err(err).Msg("platform initialization failed")
		api.AddGuard(func(w http.ResponseWriter, r *http.Request) bool {
			bad(w, 503, "平台初始化失败，请检查本机日志")
			return false
		})
		return
	}
	if err = s.initAccounts(); err != nil {
		_ = s.Close()
		logger.Error().Err(err).Msg("account initialization failed")
		api.AddGuard(func(w http.ResponseWriter, r *http.Request) bool {
			bad(w, 503, "账号数据库初始化失败")
			return false
		})
		return
	}
	api.HandleFunc("api/platform/", s.serve)
	stored, _ := readAll[Channel](s.store, "restored_channels")
	s.restoreChannels(stored)
	s.applyDeviceOverrides()
	api.HandleFunc("platform/", platformUIHandler())
	instance = s
	s.unobserve = streams.OnProducerDial(s.observeConnection)
	s.wg.Add(1)
	go s.loop()
	api.AddGuard(s.accountGuard)
	logger.Info().Msg("见家已启用 /platform/")
}
func NewServer(cfg Config, channels []Channel) (*Server, error) {
	if cfg.DataDir == "" {
		cfg.DataDir = "platform-data"
	}
	var err error
	cfg.DataDir, err = filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return nil, err
	}
	if cfg.DataDir, err = filepath.EvalSymlinks(cfg.DataDir); err != nil {
		return nil, err
	}
	if cfg.SegmentSeconds < 2 {
		cfg.SegmentSeconds = 60
	}
	if cfg.SegmentSeconds > 3600 {
		return nil, errors.New("片长不能超过一小时")
	}
	if cfg.FFmpeg == "" {
		cfg.FFmpeg = "ffmpeg"
	}
	if cfg.FFprobe == "" {
		cfg.FFprobe = "ffprobe"
	}
	if cfg.CacheBytes == 0 {
		cfg.CacheBytes = 20 << 30
	}
	if cfg.CacheBytes < 0 {
		return nil, errors.New("暂存配额不能为负数")
	}
	if len(cfg.LibraryRoots) == 0 {
		cfg.LibraryRoots = []string{filepath.Join(cfg.DataDir, "libraries")}
	}
	st, err := openStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{cfg: cfg, store: st, ctx: ctx, cancel: cancel, channels: channels, runs: map[string]context.CancelFunc{}, runDone: map[string]chan struct{}{}, activeJobs: map[string]bool{}, health: map[string]Health{}, jobWake: make(chan struct{}, 1)}
	s.cameraBackend = xiaomiCameraBackend{}
	s.jobCancels = map[string]context.CancelFunc{}
	s.jobDone = map[string]chan struct{}{}
	s.configuredSources = map[string]bool{}
	s.managedSources = map[string][]string{}
	for _, c := range channels {
		for _, name := range c.Alternatives {
			s.configuredSources[name] = true
		}
	}
	libs, err := readAll[Library](st, "libraries")
	if err != nil {
		st.db.Close()
		cancel()
		return nil, err
	}
	if len(libs) == 0 {
		dir := filepath.Join(cfg.LibraryRoots[0], "daily")
		if err = os.MkdirAll(dir, 0700); err != nil {
			st.db.Close()
			cancel()
			return nil, err
		}
		l := Library{ID: "local", Name: "日常录像库", Type: "local", Path: dir, Writable: true, RetentionDays: 14, QuotaBytes: 100 << 30}
		if err = s.validateLibrary(&l); err != nil {
			st.db.Close()
			cancel()
			return nil, err
		}
		_ = st.put("libraries", l.ID, l)
		_ = st.put("settings", "main", Settings{ID: "main", DefaultLibrary: l.ID, Timezone: "Asia/Shanghai", RecoveryNotifications: true})
	}
	// Interrupted jobs are explicitly retryable. Never replay old restores automatically.
	jobs, _ := readAll[Job](st, "jobs")
	for _, j := range jobs {
		if j.State == "running" {
			j.State = "interrupted"
			j.Error = "服务重启，等待手动重试"
			_ = st.put("jobs", j.ID, j)
		}
	}
	alerts, _ := readAll[Alert](st, "alerts")
	for _, a := range alerts {
		if a.Severity == "info" && a.State == "active" {
			a.State = "notice"
			_ = st.put("alerts", a.ID, a)
		}
	}
	if _, err = st.db.Exec("DELETE FROM records WHERE kind='channels'"); err != nil {
		st.db.Close()
		cancel()
		return nil, err
	}
	for _, c := range channels {
		var h Health
		_ = st.get("health", c.ID, &h)
		h.ID = c.ID
		h.State = "unknown"
		h.Reason = "待检测"
		s.health[c.ID] = h
		_ = st.put("channels", c.ID, c)
	}
	s.applyDeviceOverrides()
	return s, nil
}
func (s *Server) Close() error {
	s.cancel()
	s.cameraLifecycleMu.Lock()
	s.cameraClosed = true
	s.cameraLifecycleMu.Unlock()
	s.cameraWG.Wait()
	if s.unobserve != nil {
		s.unobserve()
	}
	s.runMu.Lock()
	for _, cancel := range s.runs {
		cancel()
	}
	s.runMu.Unlock()
	s.wg.Wait()
	s.storageMu.Lock()
	for _, entry := range s.s3Clients {
		entry.transport.CloseIdleConnections()
	}
	for _, entry := range s.webdavClients {
		entry.client.transport.CloseIdleConnections()
		entry.client.readClient.CloseIdleConnections()
	}
	s.storageMu.Unlock()
	if s.accounts != nil {
		s.accounts.mu.Lock()
		for id, flow := range s.accounts.flows {
			flow.Cancel()
			delete(s.accounts.flows, id)
		}
		s.accounts.mu.Unlock()
		_ = s.accounts.db.Close()
	}
	return s.store.db.Close()
}
func discoverChannels() []Channel {
	grouped := map[string]Channel{}
	sources := streams.GetAllSources()
	names := make([]string, 0, len(sources))
	for n := range sources {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, source := range sources[name] {
			u, err := url.Parse(source)
			if err != nil || u.Scheme != "xiaomi" {
				continue
			}
			q := u.Query()
			account := ""
			if u.User != nil {
				account = u.User.Username()
			}
			dev := stable(account + ":" + q.Get("did"))
			lens := 1
			if q.Get("channel") != "" && q.Get("channel") != "0" {
				lens = 2
			}
			id := dev + "-" + string(rune('0'+lens))
			c, exists := grouped[id]
			if !exists {
				c = Channel{ID: id, DeviceID: dev, Name: name, Model: q.Get("model"), Lens: lens}
			}
			c.Alternatives = append(c.Alternatives, name)
			if c.Routes == nil {
				c.Routes = map[string]string{}
			}
			transport := q.Get("transport")
			if transport == "" {
				transport = "lan"
			}
			c.Routes[name] = transport
			region := "cn"
			if u.User != nil {
				if v, ok := u.User.Password(); ok {
					region = v
				}
			}
			spec := SourceConfig{Name: name, AccountRef: account, Region: region, Host: u.Host, DID: q.Get("did"), Model: q.Get("model"), Transport: q.Get("transport"), Channel: q.Get("channel"), Quality: q.Get("quality")}
			if validSource(spec) {
				c.Sources = append(c.Sources, spec)
			}
			if c.Stream == "" || q.Get("transport") != "relay" {
				c.Stream = name
				c.Transport = q.Get("transport")
				if c.Transport == "" {
					c.Transport = "lan"
				}
				c.Name = name
			}
			grouped[id] = c
		}
	}
	out := make([]Channel, 0, len(grouped))
	for _, c := range grouped {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func (s *Server) channel(id string) (Channel, bool) {
	for _, c := range s.channels {
		if c.ID == id {
			return c, true
		}
	}
	return Channel{}, false
}
func (s *Server) library(id string) (Library, error) {
	var l Library
	err := s.store.get("libraries", id, &l)
	return l, err
}
func (s *Server) settings() Settings {
	var v Settings
	if s.store.get("settings", "main", &v) != nil {
		v = Settings{ID: "main", DefaultLibrary: "local", Timezone: "Asia/Shanghai"}
	}
	return v
}
func (s *Server) recordingZone() *time.Location {
	if z, err := time.LoadLocation(s.settings().Timezone); err == nil {
		return z
	}
	return time.Local
}
func (s *Server) freeBytes(name string) (uint64, error) {
	if s.freeSpaceFn != nil {
		return s.freeSpaceFn(name)
	}
	return freeSpace(name)
}
func (s *Server) rtspURL(stream string) string {
	return "rtsp://127.0.0.1:" + rtsp.Port + "/" + url.PathEscape(stream)
}
func jsonResponse(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
func bad(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
func body(r *http.Request, v any) error {
	defer r.Body.Close()
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return e
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		return errors.New("请求只能包含一个 JSON 对象")
	}
	return nil
}
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if s.accounts != nil {
		if !s.authenticate(w, r) {
			return
		}
		if s.accountAPI(w, r) {
			return
		}
		if s.xiaomiAPI(w, r) {
			return
		}
		if !s.authorizePlatform(w, r) {
			return
		}
	}
	if !strings.HasSuffix(r.URL.Path, "/recovery/apply") && !strings.Contains(r.URL.Path, "/api/platform/devices/") {
		s.controlMu.RLock()
		defer s.controlMu.RUnlock()
	}
	if (r.Method == "GET" || r.Method == "HEAD") && (strings.Contains(r.URL.Path, "/media/") || strings.HasSuffix(r.URL.Path, "/file") || strings.Contains(r.URL.Path, "/hls/")) {
		s.artifactMu.RLock()
		defer s.artifactMu.RUnlock()
	}
	// The identity gate runs before routing. Reject cross-site mutations on loopback too.
	if r.Method != "GET" && r.Method != "HEAD" {
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			bad(w, 403, "拒绝跨站请求")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, e := url.Parse(origin)
			if e != nil || u.Host != r.Host {
				bad(w, 403, "请求来源不匹配")
				return
			}
		}
	}
	s.route(w, r)
}
