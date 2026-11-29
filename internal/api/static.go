package api

import (
	"net/http"
	"strings"

	"github.com/AlexxIT/go2rtc/www"
)

func initStatic(staticDir string) {
	var root http.FileSystem
	if staticDir != "" {
		log.Info().Str("dir", staticDir).Msg("[api] serve static")
		root = http.Dir(staticDir)
	} else {
		root = http.FS(www.Static)
	}

	HandleFunc("", applicationEntry(root, basePath))
}

// Only the media modules belong to the embedded legacy assets. The application
// itself is served by platform; custom static roots cannot restore the old UI.
func applicationEntry(root http.FileSystem, prefix string) http.HandlerFunc {
	files := http.FileServer(root)
	return func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, prefix)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if isApplicationPage(path) {
			w.Header().Set("Cache-Control", "no-cache")
			http.Redirect(w, r, prefix+"/platform/", http.StatusFound)
			return
		}
		switch path {
		case "/video-rtc.js", "/video-stream.js":
			r.URL.Path = path
			files.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}
}

func IsApplicationEntry(path string) bool {
	return isApplicationPage(strings.TrimPrefix(path, basePath))
}

func isApplicationPage(path string) bool {
	switch path {
	case "/", "/index.html", "/platform", "/stream.html", "/config.html", "/add.html", "/links.html", "/log.html", "/net.html", "/webrtc.html", "/webrtc-sync.html", "/hls.html":
		return true
	}
	return false
}
