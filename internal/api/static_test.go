package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/www"
)

func TestApplicationEntryAndMediaModules(t *testing.T) {
	for _, prefix := range []string{"", "/nvr"} {
		h := applicationEntry(http.FS(www.Static), prefix)
		for _, old := range []string{"/", "/index.html", "/stream.html", "/config.html"} {
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest("GET", prefix+old+"?src=old", nil))
			if w.Code != http.StatusFound || w.Header().Get("Location") != prefix+"/platform/" {
				t.Fatalf("%s: status=%d location=%q", prefix+old, w.Code, w.Header().Get("Location"))
			}
		}
		for _, name := range []string{"video-rtc.js", "video-stream.js"} {
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest("GET", prefix+"/"+name, nil))
			if w.Code != 200 || !strings.Contains(w.Body.String(), "VideoRTC") {
				t.Fatalf("media module unavailable: %s status=%d", name, w.Code)
			}
		}
		for _, name := range []string{"schema.json", "main.js", "not-found"} {
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest("GET", prefix+"/"+name, nil))
			if w.Code != 404 {
				t.Fatalf("removed asset %s status=%d", name, w.Code)
			}
		}
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("POST", prefix+"/", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatal(w.Code)
		}
	}
}
