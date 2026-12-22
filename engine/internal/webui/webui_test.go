package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

func get(h http.Handler, path, accept string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Accept", accept)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHandler(t *testing.T) {
	h := handler(fstest.MapFS{
		"index.html":         {Data: []byte("<h1>the UI</h1>")},
		"favicon.svg":        {Data: []byte("<svg/>")},
		"assets/_index-1.js": {Data: []byte("the script")},
	})
	const page, forever = "no-cache", "max-age=31536000, immutable"
	for _, tc := range []struct {
		path, accept string
		status       int
		contentType  string
		cache        string
		body         string
	}{
		{"/", browserAccept, 200, "text/html; charset=utf-8", page, "<h1>the UI</h1>"},
		{"/", "*/*", 200, "text/html; charset=utf-8", page, "<h1>the UI</h1>"},
		{"/favicon.svg", "*/*", 200, "image/svg+xml", page, "<svg/>"},
		{"/assets/_index-1.js", "*/*", 200, "text/javascript; charset=utf-8", forever, "the script"},
		// Pages that only the router in the UI knows.
		{"/zones", browserAccept, 200, "text/html; charset=utf-8", page, "<h1>the UI</h1>"},
		{"/zones/example.com", browserAccept, 200, "text/html; charset=utf-8", page, "<h1>the UI</h1>"},
		{"/assets/_index-0.js", browserAccept, 200, "text/html; charset=utf-8", page, "<h1>the UI</h1>"},
		// A missing file is an error, and directories are not listed.
		{"/assets/_index-0.js", "*/*", 404, "text/plain; charset=utf-8", "", "404 page not found\n"},
		{"/assets/", "*/*", 404, "text/plain; charset=utf-8", "", "404 page not found\n"},
		{"/../webui.go", "*/*", 404, "text/plain; charset=utf-8", "", "404 page not found\n"},
	} {
		w := get(h, tc.path, tc.accept)
		if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Content-Type") != tc.contentType {
			t.Errorf("%s (Accept: %s): got %d, %s, %q", tc.path, tc.accept, w.Code, w.Header().Get("Content-Type"), w.Body)
		}
		if got := w.Header().Get("Cache-Control"); got != tc.cache {
			t.Errorf("%s: Cache-Control is %q, want %q", tc.path, got, tc.cache)
		}
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
			t.Errorf("%s: the Content-Security-Policy is %q", tc.path, csp)
		}
	}
}

func TestHandlerWithoutUI(t *testing.T) {
	w := get(handler(fstest.MapFS{".gitkeep": {}}), "/", browserAccept)
	if w.Code != 404 || !strings.Contains(w.Body.String(), "make assets") {
		t.Errorf("got %d, %q", w.Code, w.Body)
	}
}

// The content of dist depends on whether the UI has been built, so this only
// checks that the embedded files can be served.
func TestEmbedded(t *testing.T) {
	if w := get(Handler(), "/.gitkeep", "*/*"); w.Code != 200 {
		t.Errorf("got %d for a file that is in every clone", w.Code)
	}
}
