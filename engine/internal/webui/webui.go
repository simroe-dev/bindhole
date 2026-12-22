// Package webui serves the web UI, which is embedded in the binary. The build
// puts it into the dist directory; see `make assets` and the Dockerfile.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// The prefix "all:" adds the files that start with a dot or an underscore.
// Without it a fresh clone does not compile, as its dist has only .gitkeep.
//
//go:embed all:dist
var embedded embed.FS

// The UI loads everything from its own server. Other sites must not show it in
// a frame, where they could trick someone into clicking.
const contentSecurityPolicy = "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Handler serves the web UI.
func Handler() http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // not possible: the path is valid
	}
	return handler(dist)
}

func handler(dist fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if !isFile(dist, name) {
			// The UI has addresses such as /zones/example.com that exist only
			// in its router, so a page request gets index.html. For a missing
			// script or image that would be wrong, but browsers do not ask for
			// those as text/html.
			if name != "" && !strings.Contains(r.Header.Get("Accept"), "text/html") {
				http.NotFound(w, r)
				return
			}
			name = "index.html"
		}
		if !isFile(dist, name) {
			http.Error(w, "This build of bindholed has no web UI. `make build` includes it; for `make dev-engine` run `make assets` first.", http.StatusNotFound)
			return
		}
		// Vite puts a hash of the content into the names of the files in assets, so
		// a browser can keep them. All others may be different in the next version.
		// An old index.html would ask for scripts that are gone.
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.ServeFileFS(w, r, dist, name)
	})
}

func isFile(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && info.Mode().IsRegular()
}
