package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuardBlocksBeforePlatformInitialization(t *testing.T) {
	guardsMu.Lock()
	saved := guards
	guards = nil
	guardsMu.Unlock()
	defer func() { guardsMu.Lock(); guards = saved; guardsMu.Unlock() }()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	w := httptest.NewRecorder()
	guarded(next, true).ServeHTTP(w, httptest.NewRequest("GET", "/api/config", nil))
	if w.Code != 503 {
		t.Fatal("initialization window exposed API", w.Code)
	}
	AddGuard(func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(403); return false })
	w = httptest.NewRecorder()
	guarded(next, true).ServeHTTP(w, httptest.NewRequest("GET", "/api/config", nil))
	if w.Code != 403 {
		t.Fatal("guard not applied", w.Code)
	}
}
func TestGuardDoesNotChangeStandaloneGo2RTC(t *testing.T) {
	guardsMu.Lock()
	saved := guards
	guards = nil
	guardsMu.Unlock()
	defer func() { guardsMu.Lock(); guards = saved; guardsMu.Unlock() }()
	w := httptest.NewRecorder()
	guarded(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), false).ServeHTTP(w, httptest.NewRequest("GET", "/api/streams", nil))
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
}
