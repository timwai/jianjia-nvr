package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"golang.org/x/crypto/bcrypt"
)

type localUser struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	Display   string    `json:"display"`
	Role      string    `json:"role"`
	Channels  []string  `json:"channels"`
	Enabled   bool      `json:"enabled"`
	LastLogin time.Time `json:"last_login"`
	Password  string    `json:"-"`
}
type loginAttempt struct {
	Count int
	Until time.Time
}
type accountStore struct {
	db       *sql.DB
	mu       sync.Mutex
	attempts map[string]loginAttempt
	flows    map[string]*xiaomiFlow
	newCloud func(context.Context) xiaomiLogin
	devices  func(string, string) ([]xiaomiDevice, error)
}
type userContext struct{}

var dummyPasswordOnce sync.Once
var dummyPasswordHash []byte

func (s *Server) initAccounts() error {
	dummyPasswordOnce.Do(func() { dummyPasswordHash, _ = bcrypt.GenerateFromPassword([]byte(uid()+uid()), 12) })
	dir := filepath.Join(s.cfg.DataDir, "identity")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	if e := os.Chmod(dir, 0700); e != nil {
		return e
	}
	name := filepath.Join(dir, "accounts.db")
	db, e := sql.Open("sqlite", name)
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA journal_mode=WAL", "PRAGMA busy_timeout=5000", "CREATE TABLE IF NOT EXISTS users(id TEXT PRIMARY KEY,username TEXT UNIQUE NOT NULL,data BLOB NOT NULL,password TEXT NOT NULL)", "CREATE TABLE IF NOT EXISTS sessions(id TEXT PRIMARY KEY,user TEXT NOT NULL,expires INTEGER NOT NULL)", "CREATE INDEX IF NOT EXISTS sessions_user ON sessions(user)"} {
		if _, e = db.Exec(q); e != nil {
			db.Close()
			return e
		}
	}
	if e = os.Chmod(name, 0600); e != nil {
		db.Close()
		return e
	}
	s.accounts = &accountStore{db: db, attempts: map[string]loginAttempt{}}
	return s.initXiaomiAccounts()
}
func (s *Server) users() ([]localUser, error) {
	rows, e := s.accounts.db.Query("SELECT data FROM users ORDER BY username")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	users := []localUser{}
	for rows.Next() {
		var raw []byte
		var u localUser
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &u); e != nil {
			return nil, e
		}
		users = append(users, u)
	}
	return users, rows.Err()
}
func (s *Server) currentUser(r *http.Request) *localUser {
	u, _ := r.Context().Value(userContext{}).(*localUser)
	return u
}
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Cookie")
	users, e := s.users()
	if e != nil {
		bad(w, 503, "账号数据库不可用")
		return false
	}
	if len(users) == 0 {
		if isPublicAuth(r.URL.Path) {
			return true
		}
		bad(w, 428, "请先在本机创建管理员账号")
		return false
	}
	if cookie, e := r.Cookie("jianjia_session"); e == nil && len(cookie.Value) == 64 {
		digest := sha256.Sum256([]byte(cookie.Value))
		var id string
		if s.accounts.db.QueryRow("SELECT user FROM sessions WHERE id=? AND expires>?", hex.EncodeToString(digest[:]), time.Now().Unix()).Scan(&id) == nil {
			for i := range users {
				if users[i].ID == id && users[i].Enabled {
					*r = *r.WithContext(context.WithValue(r.Context(), userContext{}, &users[i]))
					sessionID := hex.EncodeToString(digest[:])
					api.SetSessionCheck(r, func() bool {
						var n int
						return s.accounts.db.QueryRow("SELECT COUNT(*) FROM sessions WHERE id=? AND expires>?", sessionID, time.Now().Unix()).Scan(&n) == nil && n == 1
					})
					return true
				}
			}
		}
	}
	if isPublicAuth(r.URL.Path) {
		return true
	}
	bad(w, 401, "请登录见家 NVR")
	return false
}
func isPublicAuth(path string) bool {
	return strings.HasSuffix(path, "/api/platform/auth/status") || strings.HasSuffix(path, "/api/platform/auth/login") || strings.HasSuffix(path, "/api/platform/auth/setup")
}
func sameSite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == "GET" || r.Method == "HEAD" {
		return true
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		bad(w, 403, "拒绝跨站请求")
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if origin != "http://"+r.Host && origin != "https://"+r.Host {
			bad(w, 403, "请求来源不匹配")
			return false
		}
	}
	return true
}
func (s *Server) accountGuard(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if strings.HasSuffix(path, "/api/ws") {
		origin := r.Header.Get("Origin")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host) {
			bad(w, 403, "拒绝跨站媒体连接")
			return false
		}
	}
	// The application shell and fixed static modules are needed before login.
	if !strings.Contains(path, "/api/") {
		if (r.Method == "GET" || r.Method == "HEAD") && (api.IsApplicationEntry(path) || strings.Contains(path, "/platform/") || strings.HasSuffix(path, "/video-rtc.js") || strings.HasSuffix(path, "/video-stream.js")) {
			return true
		}
	}
	if !sameSite(w, r) || !s.authenticate(w, r) {
		return false
	}
	u := s.currentUser(r)
	if u == nil || u.Role == "admin" || strings.Contains(path, "/api/platform/") {
		return true
	}
	if strings.HasSuffix(path, "/api/ws") {
		// Only named, approved sources can be consumed. Raw URLs and aliases to
		// arbitrary protocols never reach the underlying go2rtc API for a member.
		if r.Method != "GET" || r.URL.Query().Get("dst") != "" || !s.allowedStream(u, r.URL.Query().Get("src")) {
			bad(w, 403, "无权观看该通道")
			return false
		}
		return true
	}
	bad(w, 403, "此接口仅管理员可用")
	return false
}
func permitted(u *localUser, channel string) bool {
	if u == nil || u.Role == "admin" {
		return true
	}
	if len(u.Channels) == 0 {
		return true
	}
	for _, id := range u.Channels {
		if channel == id {
			return true
		}
	}
	return false
}
func (s *Server) allowedStream(u *localUser, stream string) bool {
	s.controlMu.RLock()
	defer s.controlMu.RUnlock()
	for _, c := range s.channels {
		if !permitted(u, c.ID) {
			continue
		}
		for _, name := range c.Alternatives {
			if stream == name {
				return true
			}
		}
	}
	return false
}
func (s *Server) allowedLocation(u *localUser, id string) bool {
	seg, _, e := s.store.location(id)
	return e == nil && permitted(u, seg.ChannelID)
}
func (s *Server) authorizePlatform(w http.ResponseWriter, r *http.Request) bool {
	u := s.currentUser(r)
	if u == nil || u.Role == "admin" {
		return true
	}
	p := r.URL.Path[strings.Index(r.URL.Path, "/api/platform/")+len("/api/platform/"):]
	parts := strings.Split(p, "/")
	if (r.Method == "GET" || r.Method == "HEAD") && len(parts) == 3 && parts[0] == "channels" && parts[2] == "connection" && permitted(u, parts[1]) {
		return true
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		if p == "state" {
			return true
		}
		if u.Role == "member" {
			if p == "segments" {
				return true
			}
			if len(parts) == 3 && parts[0] == "media" && parts[2] == "original" && s.allowedLocation(u, parts[1]) {
				return true
			}
			if parts[0] == "jobs" && (len(parts) == 2 || len(parts) == 3 && parts[2] == "file" || len(parts) == 4 && parts[2] == "hls") {
				var j Job
				if s.store.get("jobs", parts[1], &j) == nil && j.Owner == u.ID && permitted(u, j.ChannelID) {
					return true
				}
			}
		}
	} else if u.Role == "member" {
		if r.Method == "POST" && (p == "jobs" || p == "bookmarks") {
			return true
		}
		if r.Method == "DELETE" && len(parts) == 2 && parts[0] == "bookmarks" {
			var b Bookmark
			if s.store.get("bookmarks", parts[1], &b) == nil && permitted(u, b.ChannelID) {
				return true
			}
		}
	}
	bad(w, 403, "当前账号没有此操作权限")
	return false
}
func isLoopback(r *http.Request) bool {
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return false
	}
	name := r.Host
	if h, _, e := net.SplitHostPort(name); e == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	return name == "localhost" || net.ParseIP(name) != nil && net.ParseIP(name).IsLoopback()
}
func sessionCookie(w http.ResponseWriter, r *http.Request, value string, remember bool) {
	c := http.Cookie{Name: "jianjia_session", Value: value, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode}
	if value == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(1, 0)
	} else if remember {
		c.MaxAge = 30 * 24 * 3600
		c.Expires = time.Now().Add(30 * 24 * time.Hour)
	}
	http.SetCookie(w, &c)
}
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u localUser, remember bool) error {
	raw := make([]byte, 32)
	if _, e := rand.Read(raw); e != nil {
		return e
	}
	value := hex.EncodeToString(raw)
	digest := sha256.Sum256([]byte(value))
	expiry := 12 * time.Hour
	if remember {
		expiry = 30 * 24 * time.Hour
	}
	_, _ = s.accounts.db.Exec("DELETE FROM sessions WHERE expires<=?", time.Now().Unix())
	if _, e := s.accounts.db.Exec("INSERT INTO sessions(id,user,expires) VALUES(?,?,?)", hex.EncodeToString(digest[:]), u.ID, time.Now().Add(expiry).Unix()); e != nil {
		return e
	}
	u.LastLogin = time.Now().UTC()
	b, _ := json.Marshal(u)
	_, _ = s.accounts.db.Exec("UPDATE users SET data=? WHERE id=?", b, u.ID)
	sessionCookie(w, r, value, remember)
	return nil
}

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{2,31}$`)

func (s *Server) validateUser(u localUser, password string, creating bool) error {
	s.controlMu.RLock()
	defer s.controlMu.RUnlock()
	if !usernamePattern.MatchString(u.Username) || strings.TrimSpace(u.Display) == "" || len(u.Display) > 100 {
		return errors.New("用户名需为 3–32 位字母、数字、点、下划线或横线，并填写显示名称")
	}
	if u.Role != "admin" && u.Role != "member" && u.Role != "viewer" {
		return errors.New("角色无效")
	}
	if (creating || password != "") && (len(password) < 8 || len(password) > 72) {
		return errors.New("密码需为 8–72 字节")
	}
	for _, id := range u.Channels {
		found := false
		for _, c := range s.channels {
			if c.ID == id {
				found = true
			}
		}
		if !found {
			return errors.New("通道范围包含不存在的通道")
		}
	}
	return nil
}
func (s *Server) accountAPI(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path[strings.Index(r.URL.Path, "/api/platform/")+len("/api/platform/"):]
	if !strings.HasPrefix(p, "auth/") && p != "users" && !strings.HasPrefix(p, "users/") {
		return false
	}
	if !sameSite(w, r) {
		return true
	}
	if p == "auth/status" && r.Method == "GET" {
		users, e := s.users()
		if e != nil {
			bad(w, 503, "账号数据库不可用")
			return true
		}
		jsonResponse(w, map[string]any{"initialized": len(users) > 0, "user": s.currentUser(r), "can_setup": len(users) == 0 && isLoopback(r)})
		return true
	}
	if p == "auth/login" && r.Method == "POST" {
		var v struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Remember bool   `json:"remember"`
		}
		if body(r, &v) != nil || len(v.Password) > 72 {
			bad(w, 400, "登录参数无效")
			return true
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		s.accounts.mu.Lock()
		defer s.accounts.mu.Unlock()
		now := time.Now()
		for k, a := range s.accounts.attempts {
			if now.After(a.Until) {
				delete(s.accounts.attempts, k)
			}
		}
		a := s.accounts.attempts[host]
		if a.Count >= 6 {
			bad(w, 429, "登录尝试过多，请 15 分钟后重试")
			return true
		}
		var raw []byte
		var hash string
		var u localUser
		e := s.accounts.db.QueryRow("SELECT data,password FROM users WHERE username=?", v.Username).Scan(&raw, &hash)
		_ = json.Unmarshal(raw, &u)
		comparison := []byte(hash)
		if e != nil {
			comparison = dummyPasswordHash
		}
		passwordError := bcrypt.CompareHashAndPassword(comparison, []byte(v.Password))
		if e != nil || !u.Enabled || passwordError != nil {
			if len(s.accounts.attempts) > 10000 {
				bad(w, 429, "登录暂时受限，请稍后重试")
				return true
			}
			a.Count++
			a.Until = now.Add(15 * time.Minute)
			s.accounts.attempts[host] = a
			bad(w, 401, "用户名或密码不正确，或账号已停用")
			return true
		}
		delete(s.accounts.attempts, host)
		if e = s.startSession(w, r, u, v.Remember); e != nil {
			bad(w, 500, "登录会话保存失败")
			return true
		}
		jsonResponse(w, u)
		return true
	}
	if p == "auth/logout" && r.Method == "POST" {
		if c, e := r.Cookie("jianjia_session"); e == nil {
			d := sha256.Sum256([]byte(c.Value))
			_, _ = s.accounts.db.Exec("DELETE FROM sessions WHERE id=?", hex.EncodeToString(d[:]))
		}
		sessionCookie(w, r, "", false)
		jsonResponse(w, map[string]bool{"ok": true})
		return true
	}
	s.accounts.mu.Lock()
	defer s.accounts.mu.Unlock()
	users, e := s.users()
	if e != nil {
		bad(w, 500, "账号读取失败")
		return true
	}
	setup := p == "auth/setup" && r.Method == "POST"
	actor := s.currentUser(r)
	if setup {
		if len(users) != 0 || !isLoopback(r) {
			bad(w, 403, "仅可在本机创建首位管理员")
			return true
		}
	} else if actor == nil || actor.Role != "admin" {
		bad(w, 403, "仅管理员可管理账号")
		return true
	}
	if !setup {
		valid := false
		for _, u := range users {
			if u.ID == actor.ID && u.Enabled && u.Role == "admin" {
				valid = true
			}
		}
		if check := api.SessionCheck(r); !valid || check == nil || !check() {
			bad(w, 401, "管理会话已失效，请重新登录")
			return true
		}
	}
	if p == "users" && r.Method == "GET" {
		jsonResponse(w, users)
		return true
	}
	id := strings.TrimPrefix(p, "users/")
	var old *localUser
	for i := range users {
		if users[i].ID == id {
			old = &users[i]
		}
	}
	if setup || (p == "users" && r.Method == "POST") || (old != nil && r.Method == "PUT") {
		var v struct {
			ID       string   `json:"id"`
			Username string   `json:"username"`
			Display  string   `json:"display"`
			Role     string   `json:"role"`
			Channels []string `json:"channels"`
			Enabled  bool     `json:"enabled"`
			Password string   `json:"password"`
		}
		if body(r, &v) != nil {
			bad(w, 400, "账号参数无效")
			return true
		}
		u := localUser{ID: uid(), Username: v.Username, Display: v.Display, Role: v.Role, Channels: v.Channels, Enabled: v.Enabled}
		if old != nil {
			u.ID = old.ID
			u.LastLogin = old.LastLogin
		}
		if setup {
			u.Role = "admin"
			u.Enabled = true
		}
		if e = s.validateUser(u, v.Password, old == nil); e != nil {
			bad(w, 400, e.Error())
			return true
		}
		if u.Role == "admin" {
			u.Channels = nil
		}
		if old != nil && actor.ID == old.ID && (!u.Enabled || u.Role != "admin") {
			bad(w, 409, "不能停用当前管理员或降低当前账号权限")
			return true
		}
		for _, other := range users {
			if other.Username == u.Username && other.ID != u.ID {
				bad(w, 409, "用户名已存在")
				return true
			}
		}
		var hash string
		if old != nil {
			if e = s.accounts.db.QueryRow("SELECT password FROM users WHERE id=?", old.ID).Scan(&hash); e != nil {
				bad(w, 500, "账号读取失败")
				return true
			}
		}
		if v.Password != "" {
			b, e := bcrypt.GenerateFromPassword([]byte(v.Password), 12)
			if e != nil {
				bad(w, 500, "密码保存失败")
				return true
			}
			hash = string(b)
		}
		raw, _ := json.Marshal(u)
		tx, e := s.accounts.db.Begin()
		if e != nil {
			bad(w, 500, "账号保存失败")
			return true
		}
		defer tx.Rollback()
		if _, e = tx.Exec("INSERT INTO users(id,username,data,password) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET username=excluded.username,data=excluded.data,password=excluded.password", u.ID, u.Username, raw, hash); e != nil {
			bad(w, 500, "账号保存失败")
			return true
		}
		if old != nil {
			if _, e = tx.Exec("DELETE FROM sessions WHERE user=?", u.ID); e != nil {
				bad(w, 500, "会话撤销失败")
				return true
			}
		}
		if e = tx.Commit(); e != nil {
			bad(w, 500, "账号保存失败")
			return true
		}
		if setup {
			if e = s.startSession(w, r, u, false); e != nil {
				bad(w, 500, "账号已创建，请重新登录")
				return true
			}
		}
		jsonResponse(w, u)
		return true
	}
	if old != nil && r.Method == "DELETE" {
		if old.ID == actor.ID {
			bad(w, 409, "不能删除当前登录账号")
			return true
		}
		tx, e := s.accounts.db.Begin()
		if e != nil {
			bad(w, 500, "账号删除失败")
			return true
		}
		defer tx.Rollback()
		if _, e = tx.Exec("DELETE FROM sessions WHERE user=?", old.ID); e != nil {
			bad(w, 500, "会话撤销失败")
			return true
		}
		if _, e = tx.Exec("DELETE FROM users WHERE id=?", old.ID); e != nil {
			bad(w, 500, "账号删除失败")
			return true
		}
		if e = tx.Commit(); e != nil {
			bad(w, 500, "账号删除失败")
			return true
		}
		jsonResponse(w, map[string]bool{"ok": true})
		return true
	}
	bad(w, 404, "账号接口不存在")
	return true
}
