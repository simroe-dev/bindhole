package api

import (
	"log/slog"
	"net/http"
	"net/http/httputil"
)

// ClientHeader is how Forward tells the worker where a request is from, for the worker's
// messages about changes.
const ClientHeader = "Bindhole-Client"

// NewWorker answers what Forward passes on, without any login. It is for a socket that only
// the process can reach which has authorized the requests.
func NewWorker(o Options) http.Handler {
	s := newState(o)
	for _, rt := range s.dataRoutes() {
		s.mux.HandleFunc(rt.pattern, rt.handler)
	}
	// The headers for browsers are not set here, as that process has set them.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = r.Header.Get(ClientHeader)
		s.mux.ServeHTTP(w, r)
	})
}

// Forward passes requests on to the worker that transport reaches. The token and the session
// stay behind, as the worker needs neither.
func Forward(transport http.RoundTripper) http.Handler {
	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "worker"
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("X-CSRF-Token")
			pr.Out.Header.Set(ClientHeader, pr.In.RemoteAddr)
		},
		ErrorHandler: noWorker,
	}
}

func noWorker(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil { // a client that has gone says nothing about the worker
		slog.Error("the worker does not answer", "path", r.URL.Path, "error", err)
	}
	writeError(w, http.StatusBadGateway, "no_worker",
		"bindholed cannot reach its worker. To see why: journalctl --identifier bindholed")
}
