package api

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/Easy5GCore/EasyManager/web"
)

// staticHandler serves the built UI: from Config.WebDir when set (useful
// in development), otherwise from the copy embedded at build time. Unknown
// paths fall back to index.html for client-side routing.
func (s *Server) staticHandler() http.Handler {
	var root fs.FS
	if s.d.Config.WebDir != "" {
		root = os.DirFS(s.d.Config.WebDir)
	} else {
		sub, err := fs.Sub(web.Dist, "dist")
		if err != nil {
			return http.NotFoundHandler()
		}
		root = sub
	}
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if st, err := fs.Stat(root, p); err != nil || st.IsDir() {
			if _, err := fs.Stat(root, "index.html"); err != nil {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("The EasyManager web UI was not included in this build. The API is described at /api/v1/openapi.json.\n"))
				return
			}
			r = r.Clone(r.Context())
			r.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}
