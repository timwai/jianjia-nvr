package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/app"
	bridge "github.com/AlexxIT/go2rtc/internal/xiaomi"
	camera "github.com/AlexxIT/go2rtc/pkg/xiaomi"
)

type xiaomiLogin interface {
	Login(string, string) error
	LoginWithCaptcha(string) error
	LoginWithVerify(string) error
	UserToken() (string, string)
}
type xiaomiDevice = camera.CloudDevice
type xiaomiFlow struct {
	mu                                       sync.Mutex
	Cloud                                    xiaomiLogin
	Owner, Account, Region, Step, ExpectedID string
	Created                                  time.Time
	Context                                  context.Context
	Cancel                                   context.CancelFunc
}
type xiaomiAccount struct {
	ID         string    `json:"id"`
	Account    string    `json:"account"`
	Region     string    `json:"region"`
	State      string    `json:"state"`
	Updated    time.Time `json:"updated"`
	Devices    int       `json:"devices"`
	Channels   int       `json:"channels"`
	Names      []string  `json:"names"`
	Configured bool      `json:"configured"`
}
type xiaomiSecret struct {
	Account xiaomiAccount `json:"account"`
	Token   string        `json:"token"`
}

func (s *Server) initXiaomiAccounts() error {
	if _, e := s.accounts.db.Exec("CREATE TABLE IF NOT EXISTS xiaomi(id TEXT PRIMARY KEY,data BLOB NOT NULL)"); e != nil {
		return e
	}
	s.accounts.flows = map[string]*xiaomiFlow{}
	s.accounts.newCloud = func(ctx context.Context) xiaomiLogin { return camera.NewCloud(bridge.AppXiaomiHome).WithContext(ctx) }
	s.accounts.devices = bridge.AccountDevices
	rows, e := s.accounts.db.Query("SELECT data FROM xiaomi")
	if e != nil {
		return e
	}
	for rows.Next() {
		var raw []byte
		var secret xiaomiSecret
		if e = rows.Scan(&raw); e != nil {
			break
		}
		if e = json.Unmarshal(raw, &secret); e != nil {
			break
		}
		bridge.RegisterAccount(secret.Account.ID, secret.Token)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return e
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.accounts.mu.Lock()
				for id, f := range s.accounts.flows {
					if time.Since(f.Created) > 10*time.Minute {
						f.Cancel()
						delete(s.accounts.flows, id)
					}
				}
				s.accounts.mu.Unlock()
			}
		}
	}()
	return nil
}
func validRegion(region string) bool {
	switch region {
	case "cn", "sg", "de", "us", "ru", "i2":
		return true
	}
	return false
}
func (s *Server) xiaomiAccounts() ([]xiaomiAccount, error) {
	list := map[string]xiaomiAccount{}
	for _, id := range bridge.AccountIDs() {
		list[id] = xiaomiAccount{ID: id, Account: id, Region: "cn", State: "unchecked", Configured: bridge.IsConfiguredAccount(id), Names: []string{}}
	}
	rows, e := s.accounts.db.Query("SELECT data FROM xiaomi")
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var raw []byte
		var secret xiaomiSecret
		if e = rows.Scan(&raw); e != nil {
			break
		}
		if e = json.Unmarshal(raw, &secret); e != nil {
			break
		}
		secret.Account.Configured = list[secret.Account.ID].Configured
		list[secret.Account.ID] = secret.Account
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return nil, e
	}
	devices := map[string]map[string]bool{}
	for _, c := range s.channels {
		seen := map[string]bool{}
		for _, src := range c.Sources {
			if seen[src.AccountRef] {
				continue
			}
			seen[src.AccountRef] = true
			a := list[src.AccountRef]
			a.ID = src.AccountRef
			if a.Account == "" {
				a.Account = src.AccountRef
			}
			a.Region = src.Region
			a.Channels++
			a.Names = append(a.Names, c.Name)
			if devices[a.ID] == nil {
				devices[a.ID] = map[string]bool{}
			}
			devices[a.ID][c.DeviceID] = true
			a.Devices = len(devices[a.ID])
			list[a.ID] = a
		}
	}
	result := []xiaomiAccount{}
	for _, a := range list {
		var status struct {
			State   string    `json:"state"`
			Updated time.Time `json:"updated"`
		}
		if s.store.get("xiaomi_status", a.ID, &status) == nil {
			a.State = status.State
			a.Updated = status.Updated
		}
		result = append(result, a)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}
func (s *Server) xiaomiAPI(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path[strings.Index(r.URL.Path, "/api/platform/")+len("/api/platform/"):]
	if !strings.HasPrefix(p, "xiaomi") {
		return false
	}
	u := s.currentUser(r)
	if u == nil || u.Role != "admin" {
		bad(w, 403, "仅管理员可管理小米账号")
		return true
	}
	if !sameSite(w, r) {
		return true
	}
	if p == "xiaomi/accounts" && r.Method == "GET" {
		s.controlMu.RLock()
		list, e := s.xiaomiAccounts()
		s.controlMu.RUnlock()
		if e != nil {
			bad(w, 500, "账号读取失败")
		} else {
			jsonResponse(w, list)
		}
		return true
	}
	if p == "xiaomi/auth" && r.Method == "POST" {
		s.xiaomiAuthenticate(w, r, u)
		return true
	}
	parts := strings.Split(p, "/")
	if len(parts) == 3 && parts[0] == "xiaomi" && parts[1] == "auth" && r.Method == "DELETE" {
		s.accounts.mu.Lock()
		if f := s.accounts.flows[parts[2]]; f != nil && f.Owner == u.ID {
			f.Cancel()
			delete(s.accounts.flows, parts[2])
		}
		s.accounts.mu.Unlock()
		jsonResponse(w, map[string]bool{"ok": true})
		return true
	}
	if len(parts) >= 3 && parts[0] == "xiaomi" && parts[1] == "accounts" {
		id := parts[2]
		s.controlMu.RLock()
		list, e := s.xiaomiAccounts()
		s.controlMu.RUnlock()
		if e != nil {
			bad(w, 500, "账号读取失败")
			return true
		}
		var account *xiaomiAccount
		for i := range list {
			if list[i].ID == id {
				account = &list[i]
			}
		}
		if account == nil {
			bad(w, 404, "账号不存在")
			return true
		}
		if r.Method == "DELETE" && len(parts) == 3 {
			if account.Channels > 0 {
				bad(w, 409, "账号仍被摄像头通道使用，请保留授权或先移除对应源配置")
				return true
			}
			if account.Configured {
				if e = app.PatchConfig([]string{"xiaomi", id}, nil); e != nil {
					bad(w, 409, "原配置无法更新，未解绑账号")
					return true
				}
			}
			if _, e = s.accounts.db.Exec("DELETE FROM xiaomi WHERE id=?", id); e != nil {
				bad(w, 500, "解绑失败")
				return true
			}
			bridge.RemoveAccount(id)
			jsonResponse(w, map[string]bool{"ok": true})
			return true
		}
		if len(parts) == 4 && parts[3] == "devices" && r.Method == "GET" {
			devices, e := s.accounts.devices(id, account.Region)
			if e != nil {
				_ = s.store.put("xiaomi_status", id, map[string]any{"state": "unavailable", "updated": time.Now().UTC()})
				bad(w, 502, "小米设备列表读取失败，请检查授权和网络")
				return true
			}
			cameras := []xiaomiDevice{}
			for _, d := range devices {
				v := bridge.Device{Model: d.Model}
				if v.HasCamera() {
					cameras = append(cameras, d)
				}
			}
			_ = s.store.put("xiaomi_status", id, map[string]any{"state": "ready", "updated": time.Now().UTC()})
			jsonResponse(w, cameras)
			return true
		}
		if len(parts) == 4 && parts[3] == "import" && r.Method == "POST" {
			var v struct {
				DIDs []string `json:"dids"`
			}
			if body(r, &v) != nil || len(v.DIDs) == 0 || len(v.DIDs) > 100 {
				bad(w, 400, "请选择要导入的摄像头")
				return true
			}
			devices, e := s.accounts.devices(id, account.Region)
			if e != nil {
				bad(w, 502, "小米设备列表读取失败，未修改通道")
				return true
			}
			selected := map[string]bool{}
			deviceNames := map[string]string{}
			for _, did := range v.DIDs {
				selected[did] = true
			}
			sources := []SourceConfig{}
			for _, d := range devices {
				deviceNames[d.DID] = d.Name
				if !selected[d.DID] {
					continue
				}
				v := bridge.Device{Model: d.Model}
				if !v.HasCamera() {
					continue
				}
				delete(selected, d.DID)
				base := "mi-" + stable(id+":"+d.DID)
				spec := SourceConfig{Name: base + "-relay", AccountRef: id, Region: account.Region, Host: "relay", DID: d.DID, Model: d.Model, Transport: "relay"}
				sources = append(sources, spec)
				if ip := net.ParseIP(d.IP); ip != nil {
					spec.Name = base + "-lan"
					spec.Host = ip.String()
					spec.Transport = ""
					sources = append(sources, spec)
				}
				if d.Model == "isa.camera.cw501d" {
					spec.Name = base + "-lens2"
					spec.Host = "relay"
					spec.Transport = "relay"
					spec.Channel = "1"
					sources = append(sources, spec)
				}
			}
			if len(selected) != 0 {
				bad(w, 400, "所选摄像头已不在当前账号列表")
				return true
			}
			s.controlMu.Lock()
			defer s.controlMu.Unlock()
			if check := api.SessionCheck(r); check == nil || !check() {
				bad(w, 401, "管理会话已失效，请重新登录")
				return true
			}
			restored, _ := readAll[Channel](s.store, "restored_channels")
			for _, src := range sources {
				if !validSource(src) {
					bad(w, 400, "设备连接描述无效")
					return true
				}
			}
			// Persist all sources in one transaction before applying runtime changes.
			grouped := map[string]Channel{}
			for _, src := range sources {
				lens := 1
				if src.Channel == "1" {
					lens = 2
				}
				cid := stable(src.AccountRef+":"+src.DID) + "-" + string(rune('0'+lens))
				c := grouped[cid]
				c.ID = cid
				c.Name = deviceNames[src.DID]
				if c.Name == "" {
					c.Name = src.Model
				}
				if src.Model == "isa.camera.cw501d" {
					c.Name += " · 镜头 " + string(rune('0'+lens))
				}
				c.Sources = append(c.Sources, src)
				grouped[cid] = c
			}
			for _, old := range restored {
				if added, ok := grouped[old.ID]; ok {
					seen := map[string]bool{}
					for _, src := range old.Sources {
						seen[src.Name] = true
					}
					for _, src := range added.Sources {
						if !seen[src.Name] {
							old.Sources = append(old.Sources, src)
						}
					}
					grouped[old.ID] = old
				} else {
					grouped[old.ID] = old
				}
			}
			tx, e := s.store.db.Begin()
			if e != nil {
				bad(w, 500, "导入失败")
				return true
			}
			defer tx.Rollback()
			combined := []Channel{}
			for _, c := range grouped {
				raw, _ := json.Marshal(c)
				if _, e = tx.Exec("INSERT INTO records(kind,id,data) VALUES('restored_channels',?,?) ON CONFLICT(kind,id) DO UPDATE SET data=excluded.data", c.ID, raw); e != nil {
					bad(w, 500, "导入失败")
					return true
				}
				combined = append(combined, c)
			}
			if e = tx.Commit(); e != nil {
				bad(w, 500, "导入失败")
				return true
			}
			for _, did := range v.DIDs {
				deviceID := stable(id + ":" + did)
				var override deviceOverride
				if s.store.get("device_overrides", deviceID, &override) == nil && override.Removed {
					override.Removed = false
					_ = s.store.put("device_overrides", deviceID, override)
				}
			}
			s.restoreChannels(combined)
			jsonResponse(w, map[string]int{"channels": len(s.channels)})
			return true
		}
	}
	bad(w, 404, "小米账号接口不存在")
	return true
}
func (s *Server) xiaomiAuthenticate(w http.ResponseWriter, r *http.Request, u *localUser) {
	var v struct {
		Flow      string `json:"flow"`
		AccountID string `json:"account_id"`
		Username  string `json:"username"`
		Password  string `json:"password"`
		Region    string `json:"region"`
		Captcha   string `json:"captcha"`
		Verify    string `json:"verify"`
	}
	if body(r, &v) != nil {
		bad(w, 400, "授权参数无效")
		return
	}
	s.accounts.mu.Lock()
	var f *xiaomiFlow
	if v.Flow == "" {
		if !validRegion(v.Region) || v.Username == "" || len(v.Username) > 256 || v.Password == "" || len(v.Password) > 256 {
			s.accounts.mu.Unlock()
			bad(w, 400, "请填写账号、密码和有效区域")
			return
		}
		if len(s.accounts.flows) >= 16 {
			s.accounts.mu.Unlock()
			bad(w, 429, "授权任务较多，请稍后重试")
			return
		}
		v.Flow = uid() + uid()
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
		f = &xiaomiFlow{Context: ctx, Cancel: cancel, Cloud: s.accounts.newCloud(ctx), Owner: u.ID, Account: v.Username, Region: v.Region, Step: "password", ExpectedID: v.AccountID, Created: time.Now()}
		s.accounts.flows[v.Flow] = f
	} else {
		f = s.accounts.flows[v.Flow]
	}
	s.accounts.mu.Unlock()
	if f == nil || f.Owner != u.ID || time.Since(f.Created) > 10*time.Minute {
		bad(w, 410, "授权会话已过期，请重新输入账号密码")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	stop := context.AfterFunc(r.Context(), f.Cancel)
	defer stop()
	var e error
	switch f.Step {
	case "password":
		e = f.Cloud.Login(v.Username, v.Password)
	case "captcha":
		if v.Captcha == "" || len(v.Captcha) > 64 {
			bad(w, 400, "请输入图形验证码")
			return
		}
		e = f.Cloud.LoginWithCaptcha(v.Captcha)
	case "verify":
		if v.Verify == "" || len(v.Verify) > 64 {
			bad(w, 400, "请输入安全验证码")
			return
		}
		e = f.Cloud.LoginWithVerify(v.Verify)
	default:
		bad(w, 409, "授权已完成，请重新开始")
		return
	}
	if f.Context.Err() != nil {
		s.accounts.mu.Lock()
		delete(s.accounts.flows, v.Flow)
		s.accounts.mu.Unlock()
		bad(w, 410, "授权已取消或过期，请重新开始")
		return
	}
	if e != nil {
		var challenge *camera.LoginError
		if errors.As(e, &challenge) {
			f.Step = "verify"
			if len(challenge.Captcha) > 0 {
				f.Step = "captcha"
			}
			jsonResponse(w, map[string]any{"flow": v.Flow, "step": f.Step, "challenge": challenge})
			return
		}
		s.accounts.mu.Lock()
		f.Cancel()
		delete(s.accounts.flows, v.Flow)
		s.accounts.mu.Unlock()
		bad(w, 502, "小米授权失败，请检查账号、密码与网络后重试")
		return
	}
	id, token := f.Cloud.UserToken()
	if id == "" || token == "" || f.ExpectedID != "" && f.ExpectedID != id {
		bad(w, 409, "授权账号与待更新账号不一致，请重新开始")
		return
	}
	if check := api.SessionCheck(r); check == nil || !check() {
		bad(w, 401, "管理会话已失效，请重新登录")
		return
	}
	secret := xiaomiSecret{Account: xiaomiAccount{ID: id, Account: f.Account, Region: f.Region, State: "ready", Updated: time.Now().UTC(), Names: []string{}}, Token: token}
	raw, _ := json.Marshal(secret)
	if _, e = s.accounts.db.Exec("INSERT INTO xiaomi(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data", id, raw); e != nil {
		bad(w, 500, "授权保存失败，请重试")
		return
	}
	bridge.RegisterAccount(id, token)
	_ = s.store.put("xiaomi_status", id, map[string]any{"state": "ready", "updated": time.Now().UTC()})
	f.Step = "completed"
	f.Cancel()
	s.accounts.mu.Lock()
	delete(s.accounts.flows, v.Flow)
	s.accounts.mu.Unlock()
	jsonResponse(w, map[string]any{"step": "completed", "account": secret.Account})
}
