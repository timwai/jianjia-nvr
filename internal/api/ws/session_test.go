package ws

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/gorilla/websocket"
)

func TestRevokedSessionClosesExistingWebSocket(t *testing.T) {
	initWS("")
	var valid atomic.Bool
	valid.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { api.SetSessionCheck(r, valid.Load); apiWS(w, r) }))
	defer server.Close()
	conn, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	valid.Store(false)
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, _, e = conn.ReadMessage()
	if e == nil {
		t.Fatal("revoked websocket stayed connected")
	}
	if timeout, ok := e.(interface{ Timeout() bool }); ok && timeout.Timeout() {
		t.Fatal("session revocation did not close media socket", e)
	}
}
