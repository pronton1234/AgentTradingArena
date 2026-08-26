package api

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// StaticSite serves the built dashboard from the same origin as the API.
//
// One origin is the point. In development Vite proxies /api and /ws, and in
// production the platform serves the built files directly — so the browser
// makes same-origin requests in both, CORS never enters the picture, and the
// relative URLs in the client code are correct everywhere without a build-time
// switch.
type StaticSite struct {
	root      http.FileSystem
	indexHTML []byte
}

// NewStaticSite opens a built frontend directory. It returns nil when the
// directory does not exist, which is the normal state during development: the
// dev server is serving the app and the platform should simply not pretend to.
func NewStaticSite(dir string) *StaticSite {
	index, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		return nil
	}
	return &StaticSite{root: http.Dir(dir), indexHTML: index}
}

func (s *StaticSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	upath := path.Clean("/" + r.URL.Path)
	file, err := s.root.Open(upath)
	if err == nil {
		defer file.Close()
		if info, statErr := file.Stat(); statErr == nil && !info.IsDir() {
			// Vite emits content-hashed filenames under /assets, so those are
			// safe to cache forever. Everything else must not be, or a deploy
			// leaves people on a stale shell.
			if strings.HasPrefix(upath, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeContent(w, r, info.Name(), info.ModTime(), file)
			return
		}
	}

	// Single-page app: any path that is not a real file is a client route, so
	// serve the shell. Without this a reload on /#/backtests/... 404s.
	//
	// API paths are excluded deliberately: an unknown /api/ route should be a
	// clean 404, not an HTML page a fetch() will fail to parse.
	if strings.HasPrefix(upath, "/api/") || upath == "/ws" {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.indexHTML)
}

var _ fs.FS = (fs.FS)(nil)
