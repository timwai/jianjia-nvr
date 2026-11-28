package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
	bridge "github.com/AlexxIT/go2rtc/internal/xiaomi"
	"github.com/AlexxIT/go2rtc/pkg/core"
	camera "github.com/AlexxIT/go2rtc/pkg/xiaomi"
)

func identityServer(t *testing.T) *Server {
	t.Helper()
	s := testServer(t)
	if e := s.initAccounts(); e != nil {
		t.Fatal(e)
	}
	return s
}
func identityRequest(t *testing.T, s *Server, c *http.Cookie, method, path string, value any) (*httptest.ResponseRecorder, *http.Request) {
	t.Helper()
	var b bytes.Buffer
	if value != nil {
		_ = json.NewEncoder(&b).Encode(value)
	}
	r := httptest.NewRequest(method, "http://localhost/api/platform/"+path, &b)
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("Content-Type", "application/json")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.serve(w, r)
	return w, r
}
func setupIdentity(t *testing.T, s *Server) (*http.Cookie, localUser) {
	t.Helper()
	w, _ := identityRequest(t, s, nil, "POST", "auth/setup", map[string]any{"username": "review-admin", "display": "管理员", "password": "test-only-password-01", "enabled": true})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var u localUser
	_ = json.Unmarshal(w.Body.Bytes(), &u)
	return w.Result().Cookies()[0], u
}
func addIdentity(t *testing.T, s *Server, admin *http.Cookie, name, role string, channels []string) localUser {
	t.Helper()
	w, _ := identityRequest(t, s, admin, "POST", "users", map[string]any{"username": name, "display": name, "role": role, "enabled": true, "channels": channels, "password": "test-only-password-01"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var u localUser
	_ = json.Unmarshal(w.Body.Bytes(), &u)
	return u
}
func loginIdentity(t *testing.T, s *Server, name string) *http.Cookie {
	t.Helper()
	w, _ := identityRequest(t, s, nil, "POST", "auth/login", map[string]any{"username": name, "password": "test-only-password-01", "remember": true})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	return w.Result().Cookies()[0]
}
func TestAccountsBootstrapAndSecretIsolation(t *testing.T) {
	s := identityServer(t)
	w, _ := identityRequest(t, s, nil, "GET", "state", nil)
	if w.Code != 428 {
		t.Fatal("uninitialized data exposed", w.Code)
	}
	r := httptest.NewRequest("POST", "http://localhost/api/platform/auth/setup", strings.NewReader(`{"username":"remote-admin","display":"remote","password":"test-only-password-01"}`))
	r.RemoteAddr = "192.0.2.2:1000"
	w = httptest.NewRecorder()
	s.serve(w, r)
	if w.Code != 403 {
		t.Fatal("remote bootstrap allowed", w.Code)
	}
	c, u := setupIdentity(t, s)
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || len(c.Value) != 64 {
		t.Fatal("unsafe session cookie", c)
	}
	var hash string
	_ = s.accounts.db.QueryRow("SELECT password FROM users WHERE id=?", u.ID).Scan(&hash)
	if hash == "test-only-password-01" || !strings.HasPrefix(hash, "$2") {
		t.Fatal("plaintext password")
	}
	var sessionID string
	_ = s.accounts.db.QueryRow("SELECT id FROM sessions").Scan(&sessionID)
	if sessionID == c.Value {
		t.Fatal("raw session stored")
	}
	w, _ = identityRequest(t, s, c, "GET", "users", nil)
	if bytes.Contains(w.Body.Bytes(), []byte(hash)) || bytes.Contains(w.Body.Bytes(), []byte("password")) {
		t.Fatal("password hash exposed")
	}
	j := Job{ID: uid(), Kind: "snapshot"}
	if e := s.createSnapshot(s.ctx, &j); e != nil {
		t.Fatal(e)
	}
	z, e := zip.OpenReader(j.Artifact)
	if e != nil {
		t.Fatal(e)
	}
	defer z.Close()
	for _, f := range z.File {
		r, _ := f.Open()
		raw, _ := io.ReadAll(r)
		r.Close()
		if bytes.Contains(raw, []byte(hash)) || bytes.Contains(raw, []byte(c.Value)) {
			t.Fatal("identity secret in backup", f.Name)
		}
	}
}
func TestAccountsRoleAndChannelBoundaries(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	viewer := addIdentity(t, s, admin, "review-viewer", "viewer", []string{"cam-1"})
	_ = viewer
	s.channels = append(s.channels, Channel{ID: "cam-2", Stream: "secret-other", Alternatives: []string{"secret-other"}})
	c := loginIdentity(t, s, "review-viewer")
	for _, path := range []string{"users", "segments", "xiaomi/accounts"} {
		w, _ := identityRequest(t, s, c, "GET", path, nil)
		if w.Code != 403 {
			t.Fatal("viewer authorization", path, w.Code)
		}
	}
	w, _ := identityRequest(t, s, c, "GET", "state", nil)
	if w.Code != 200 || bytes.Contains(w.Body.Bytes(), []byte("secret-other")) || bytes.Contains(w.Body.Bytes(), []byte(s.cfg.DataDir)) {
		t.Fatal("restricted state leak", w.Body.String())
	}
	for _, path := range []string{"/api/config", "/api/streams", "/api/ws?src=secret-other", "/api/ws?src=rtsp://192.0.2.1/live", "/api/ws?src=test&dst=secret-other"} {
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		r.AddCookie(c)
		w = httptest.NewRecorder()
		if s.accountGuard(w, r) || w.Code != 403 {
			t.Fatal("legacy API bypass", path, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://localhost/api/ws?src=test", nil)
	r.AddCookie(c)
	if !s.accountGuard(httptest.NewRecorder(), r) {
		t.Fatal("allowed viewer stream rejected")
	}
	r = httptest.NewRequest("GET", "http://localhost/api/ws?src=test", nil)
	r.AddCookie(c)
	r.Header.Set("Origin", "https://untrusted.example")
	w = httptest.NewRecorder()
	if s.accountGuard(w, r) || w.Code != 403 {
		t.Fatal("cross-site websocket allowed")
	}
	addIdentity(t, s, admin, "review-member", "member", []string{"cam-1"})
	c = loginIdentity(t, s, "review-member")
	seg, loc := fixture(t, s)
	w, _ = identityRequest(t, s, c, "GET", "media/"+loc.ID+"/original", nil)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("authenticated footage may be cached", w.Code, w.Header())
	}
	w, _ = identityRequest(t, s, c, "POST", "jobs", map[string]any{"kind": "replay", "source": loc.ID})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var j Job
	_ = json.Unmarshal(w.Body.Bytes(), &j)
	if j.Owner == "" || j.ChannelID != seg.ChannelID {
		t.Fatal("unowned playback")
	}
	for _, body := range []map[string]any{{"kind": "snapshot"}, {"kind": "copy", "source": "local", "target": "local"}, {"kind": "export", "channel_id": "cam-2", "start": seg.Start, "end": seg.End}} {
		w, _ = identityRequest(t, s, c, "POST", "jobs", body)
		if w.Code != 403 {
			t.Fatal("member escalation", w.Code, w.Body.String())
		}
	}
}
func TestAccountsSessionRevocationAndCSRF(t *testing.T) {
	s := identityServer(t)
	admin, a := setupIdentity(t, s)
	u := addIdentity(t, s, admin, "review-family", "member", nil)
	c := loginIdentity(t, s, u.Username)
	w, r := identityRequest(t, s, c, "GET", "state", nil)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	check := api.SessionCheck(r)
	if check == nil || !check() {
		t.Fatal("missing media session validation")
	}
	w, _ = identityRequest(t, s, admin, "PUT", "users/"+u.ID, map[string]any{"username": u.Username, "display": u.Display, "role": u.Role, "channels": []string{}, "enabled": false})
	if w.Code != 200 || check() {
		t.Fatal("session not revoked", w.Code)
	}
	w, _ = identityRequest(t, s, c, "GET", "state", nil)
	if w.Code != 401 {
		t.Fatal("disabled session accepted", w.Code)
	}
	w, _ = identityRequest(t, s, admin, "DELETE", "users/"+a.ID, nil)
	if w.Code != 409 {
		t.Fatal("deleted current administrator")
	}
	r = httptest.NewRequest("POST", "http://localhost/api/platform/auth/logout", strings.NewReader(`{}`))
	r.Header.Set("Origin", "https://untrusted.example")
	r.AddCookie(admin)
	w = httptest.NewRecorder()
	s.serve(w, r)
	if w.Code != 403 {
		t.Fatal("cross-site logout accepted", w.Code)
	}
	w, r = identityRequest(t, s, admin, "GET", "state", nil)
	check = api.SessionCheck(r)
	w, _ = identityRequest(t, s, admin, "POST", "auth/logout", map[string]any{})
	if w.Code != 200 || check() {
		t.Fatal("logout did not revoke session")
	}
}
func TestAccountsLoginThrottleAndExpiry(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	for i := 0; i < 6; i++ {
		w, _ := identityRequest(t, s, nil, "POST", "auth/login", map[string]any{"username": "review-admin", "password": "incorrect"})
		if w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
	w, _ := identityRequest(t, s, nil, "POST", "auth/login", map[string]any{"username": "review-admin", "password": "test-only-password-01"})
	if w.Code != 429 {
		t.Fatal("throttle bypass", w.Code)
	}
	_, _ = s.accounts.db.Exec("UPDATE sessions SET expires=?", time.Now().Add(-time.Second).Unix())
	w, _ = identityRequest(t, s, admin, "GET", "state", nil)
	if w.Code != 401 {
		t.Fatal("expired session accepted")
	}
}

func TestAccountsRevokedAdministratorCannotCommitStaleRequest(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	other := addIdentity(t, s, admin, "stale-admin", "admin", nil)
	cookie := loginIdentity(t, s, other.Username)
	_, oldRequest := identityRequest(t, s, cookie, "GET", "state", nil)
	w, _ := identityRequest(t, s, admin, "PUT", "users/"+other.ID, map[string]any{"username": other.Username, "display": other.Display, "role": "admin", "enabled": false, "channels": []string{}})
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	body := `{"username":"unauthorized-user","display":"bad","role":"admin","enabled":true,"password":"test-only-password-01"}`
	r := httptest.NewRequest("POST", "http://localhost/api/platform/users", strings.NewReader(body))
	r = r.WithContext(oldRequest.Context())
	w = httptest.NewRecorder()
	s.accountAPI(w, r)
	if w.Code != 401 {
		t.Fatal("stale administrator committed after revocation", w.Code)
	}
}

func TestAccountsXiaomiCancellationReleasesFlow(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	s.accounts.newCloud = func(context.Context) xiaomiLogin { return &fakeXiaomiLogin{} }
	w, _ := identityRequest(t, s, admin, "POST", "xiaomi/auth", map[string]any{"username": "test-account", "password": "test-only-password", "region": "cn"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	id := result["flow"].(string)
	flow := s.accounts.flows[id]
	w, _ = identityRequest(t, s, admin, "DELETE", "xiaomi/auth/"+id, nil)
	if w.Code != 200 || flow.Context.Err() == nil || len(s.accounts.flows) != 0 {
		t.Fatal("authorization not cancelled", w.Code)
	}
	w, _ = identityRequest(t, s, admin, "POST", "xiaomi/auth", map[string]any{"flow": id, "captcha": "ABCD"})
	if w.Code != 410 {
		t.Fatal("cancelled flow resumed", w.Code)
	}
}

type fakeXiaomiLogin struct{ step int }

func (f *fakeXiaomiLogin) Login(string, string) error {
	f.step = 1
	return &camera.LoginError{Captcha: []byte("fake-image")}
}
func (f *fakeXiaomiLogin) LoginWithCaptcha(value string) error {
	if f.step != 1 {
		return errors.New("bad step")
	}
	f.step = 2
	return &camera.LoginError{VerifyPhone: "***1234"}
}
func (f *fakeXiaomiLogin) LoginWithVerify(value string) error {
	if f.step != 2 || value != "123456" {
		return errors.New("bad code")
	}
	f.step = 3
	return nil
}
func (f *fakeXiaomiLogin) UserToken() (string, string) { return "9876543210", "test-only-xiaomi-token" }
func TestAccountsXiaomiFlowOwnershipAndImport(t *testing.T) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	s.accounts.newCloud = func(context.Context) xiaomiLogin { return &fakeXiaomiLogin{} }
	defer bridge.RemoveAccount("9876543210")
	w, _ := identityRequest(t, s, admin, "POST", "xiaomi/auth", map[string]any{"username": "test-account", "password": "test-only-password", "region": "cn"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var challenge map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &challenge)
	flow := challenge["flow"].(string)
	if challenge["step"] != "captcha" {
		t.Fatal(challenge)
	}
	addIdentity(t, s, admin, "review-admin2", "admin", nil)
	other := loginIdentity(t, s, "review-admin2")
	w, _ = identityRequest(t, s, other, "POST", "xiaomi/auth", map[string]any{"flow": flow, "captcha": "x"})
	if w.Code != 410 {
		t.Fatal("another admin consumed challenge", w.Code)
	}
	w, _ = identityRequest(t, s, admin, "POST", "xiaomi/auth", map[string]any{"flow": flow, "captcha": "ABCD"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"step":"verify"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w, _ = identityRequest(t, s, admin, "POST", "xiaomi/auth", map[string]any{"flow": flow, "verify": "123456"})
	if w.Code != 200 || strings.Contains(w.Body.String(), "test-only-xiaomi-token") {
		t.Fatal(w.Code, w.Body.String())
	}
	w, _ = identityRequest(t, s, admin, "GET", "xiaomi/accounts", nil)
	if strings.Contains(w.Body.String(), "test-only-xiaomi-token") {
		t.Fatal("token exposed")
	}
	streams.HandleFunc("xiaomi", func(string) (core.Producer, error) { return nil, errors.New("test source") })
	s.accounts.devices = func(string, string) ([]xiaomiDevice, error) {
		return []xiaomiDevice{{DID: "123456", Name: "测试双摄", Model: "isa.camera.cw501d", IP: "192.0.2.1"}}, nil
	}
	w, _ = identityRequest(t, s, admin, "POST", "xiaomi/accounts/9876543210/import", map[string]any{"dids": []string{"123456"}})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	count := len(s.channels)
	if count != 2 {
		t.Fatal("double lens not discovered", count)
	}
	w, _ = identityRequest(t, s, admin, "POST", "xiaomi/accounts/9876543210/import", map[string]any{"dids": []string{"123456"}})
	if w.Code != 200 || len(s.channels) != count {
		t.Fatal("duplicate import", w.Code, len(s.channels))
	}
	for _, c := range s.channels {
		for _, name := range c.Alternatives {
			defer streams.Delete(name)
		}
	}
}
