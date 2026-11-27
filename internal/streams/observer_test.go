package streams

import (
	"errors"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"testing"
)

func TestProducerDialObserver(t *testing.T) {
	const scheme = "observer-test"
	source := scheme + ":camera"
	expected := errors.New("connection rejected")
	HandleFunc(scheme, func(string) (core.Producer, error) { return nil, expected })
	defer delete(handlers, scheme)
	calls := 0
	stop := OnProducerDial(func(got string, e error) {
		calls++
		if got != source || !errors.Is(e, expected) {
			t.Errorf("unexpected observer event: %s %v", got, e)
		}
	})
	if _, e := GetProducer(source); !errors.Is(e, expected) {
		t.Fatal(e)
	}
	stop()
	if _, e := GetProducer(source); !errors.Is(e, expected) {
		t.Fatal(e)
	}
	if calls != 1 {
		t.Fatalf("observer removal failed: %d calls", calls)
	}
}
