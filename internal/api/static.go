package api

import (
	"io/fs"
	"net/http"
	"strings"
)

// static serves the embedded dashboard under /. It is public (the sign-in screen must load
// before there are credentials), Host-checked and rate-limited like /health, but not
// audited: one page load is several files, and the files hold no data (security.md §4).
func (s *Server) static() http.Handler {
	files := http.FileServerFS(s.cfg.Web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := &req{w: w, r: r, ip: clientIP(r), now: s.clock.Now()}
		if q.rateLimited(s.public, q.ip) {
			return
		}
		p := r.URL.Path
		// No directory listings, nothing before the first web build.
		if (p != "/" && strings.HasSuffix(p, "/")) || !built(s.cfg.Web) {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(p, "/assets/") { // Vite puts a content hash in these names
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}

func built(f fs.FS) bool {
	if f == nil {
		return false
	}
	_, err := fs.Stat(f, "index.html")
	return err == nil
}
