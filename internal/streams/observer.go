package streams

import "sync"

var dialObservers struct {
	sync.RWMutex
	next      uint64
	callbacks map[uint64]func(string, error)
}

// OnProducerDial observes connection results without changing stream behavior.
// Callbacks must be brief and must not re-enter a producer.
func OnProducerDial(fn func(source string, err error)) func() {
	if fn == nil {
		return func() {}
	}
	dialObservers.Lock()
	defer dialObservers.Unlock()
	dialObservers.next++
	id := dialObservers.next
	if dialObservers.callbacks == nil {
		dialObservers.callbacks = map[uint64]func(string, error){}
	}
	dialObservers.callbacks[id] = fn
	return func() { dialObservers.Lock(); delete(dialObservers.callbacks, id); dialObservers.Unlock() }
}
func observeDial(source string, err error) {
	dialObservers.RLock()
	list := make([]func(string, error), 0, len(dialObservers.callbacks))
	for _, fn := range dialObservers.callbacks {
		list = append(list, fn)
	}
	dialObservers.RUnlock()
	for _, fn := range list {
		fn(source, err)
	}
}
