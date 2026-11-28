package webrtc

import (
	media "github.com/AlexxIT/go2rtc/pkg/webrtc"
	pion "github.com/pion/webrtc/v4"
	"sync"
	"time"
)

func watchSession(conn *media.Conn, check func() bool) {
	if check == nil {
		return
	}
	done := make(chan struct{})
	var once sync.Once
	conn.Listen(func(msg any) {
		if state, ok := msg.(pion.PeerConnectionState); ok && state == pion.PeerConnectionStateClosed {
			once.Do(func() { close(done) })
		}
	})
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if !check() {
					_ = conn.Close()
					return
				}
			}
		}
	}()
}
