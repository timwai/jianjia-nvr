package webrtc

import (
	media "github.com/AlexxIT/go2rtc/pkg/webrtc"
	pion "github.com/pion/webrtc/v4"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRevokedSessionClosesPeerConnection(t *testing.T) {
	pc, e := pion.NewPeerConnection(pion.Configuration{})
	if e != nil {
		t.Fatal(e)
	}
	defer pc.Close()
	conn := media.NewConn(pc)
	done := make(chan struct{})
	var once sync.Once
	conn.Listen(func(msg any) {
		if state, ok := msg.(pion.PeerConnectionState); ok && state == pion.PeerConnectionStateClosed {
			once.Do(func() { close(done) })
		}
	})
	var valid atomic.Bool
	valid.Store(true)
	watchSession(conn, valid.Load)
	valid.Store(false)
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("revoked WebRTC peer remained connected")
	}
}
