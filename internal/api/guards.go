package api

import (
	"context"
	"net/http"
	"sync"
)

type sessionCheckKey struct{}

func SetSessionCheck(r *http.Request, check func() bool) {
	*r = *r.WithContext(context.WithValue(r.Context(), sessionCheckKey{}, check))
}
func SessionCheck(r *http.Request) func() bool {
	check, _ := r.Context().Value(sessionCheckKey{}).(func() bool)
	return check
}

var guardsMu sync.RWMutex
var guards []func(http.ResponseWriter, *http.Request) bool

// AddGuard installs a request gate without replacing handlers already used by
// a running listener. Guards also apply to existing protocol API endpoints.
func AddGuard(guard func(http.ResponseWriter, *http.Request) bool) {
	guardsMu.Lock()
	guards = append(guards, guard)
	guardsMu.Unlock()
}

func guarded(next http.Handler, required bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		guardsMu.RLock()
		current := append([]func(http.ResponseWriter, *http.Request) bool{}, guards...)
		guardsMu.RUnlock()
		if required && len(current) == 0 {
			http.Error(w, "platform initializing", http.StatusServiceUnavailable)
			return
		}
		for _, guard := range current {
			if !guard(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
