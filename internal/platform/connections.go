package platform

import (
	"errors"
	"net/url"
	"strings"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi"
)

func authFailure(e error) bool {
	var login *xiaomi.LoginError
	if errors.As(e, &login) {
		return true
	}
	if e == nil {
		return false
	}
	message := strings.ToLower(e.Error())
	for _, token := range []string{"401 unauthorized", "403 forbidden", "authentication rejected", "miss: auth:", "token expired", "invalid token", "pass token", "login failed", "登录失效", "授权失效"} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}
func (s *Server) observeConnection(source string, e error) {
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "xiaomi" || u.User == nil {
		return
	}
	q := u.Query()
	lens := "1"
	if q.Get("channel") != "" && q.Get("channel") != "0" {
		lens = "2"
	}
	id := stable(u.User.Username()+":"+q.Get("did")) + "-" + lens
	s.healthMu.Lock()
	_, known := s.health[id]
	s.healthMu.Unlock()
	if !known || s.ctx.Err() != nil {
		return
	}
	if e == nil {
		s.resolve("auth", id)
		return
	}
	if authFailure(e) {
		s.raise("auth", id, "小米授权失效或需要验证，请重新登录账号", "critical")
		s.setHealth(id, func(h *Health) { h.State = "auth_required"; h.Reason = "小米授权需要重新验证" })
	}
}
