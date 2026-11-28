package streams

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

type snapshotProducer struct{ core.Connection }

func (*snapshotProducer) Start() error { return nil }

func TestActiveProducersSnapshotsWithoutDial(t *testing.T) {
	s := NewStream("not-registered:must-not-dial")
	if len(s.ActiveProducers()) != 0 {
		t.Fatal("idle producer was exposed")
	}
	p := &snapshotProducer{}
	s.AddProducer(p)
	if got := s.ActiveProducers(); len(got) != 1 || got[0] != p {
		t.Fatal("external producer not exposed")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			other := &snapshotProducer{}
			s.AddProducer(other)
			s.RemoveProducer(other)
		}
	}()
	for i := 0; i < 100; i++ {
		_ = s.ActiveProducers()
	}
	<-done
	s.RemoveProducer(p)
	if len(s.ActiveProducers()) != 0 {
		t.Fatal("removed producer exposed")
	}
}
