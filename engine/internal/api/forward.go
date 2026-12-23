package api

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
)

// The web UI's process tells the worker with these what only it sees of a connection.
const (
	clientHeader = "Bindhole-Client" // the address of the client
	serverHeader = "Bindhole-Server" // the address that the client has connected to
	tlsHeader    = "Bindhole-Tls"    // set if the connection has TLS
)

// Forward passes requests on to the worker that transport reaches, which checks who may do
// what.
func Forward(transport http.RoundTripper) http.Handler {
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "worker"
			header := pr.Out.Header
			header.Set(clientHeader, pr.In.RemoteAddr)
			header.Del(serverHeader) // a client may have sent these two
			header.Del(tlsHeader)
			if local, ok := pr.In.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
				header.Set(serverHeader, local.String())
			}
			if pr.In.TLS != nil {
				header.Set(tlsHeader, "yes")
			}
		},
		ErrorHandler: forwardError,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The largest that any route takes, so that root need not deal with more.
		r.Body = http.MaxBytesReader(w, r.Body, maxNewZoneSize)
		proxy.ServeHTTP(w, r)
	})
}

func forwardError(w http.ResponseWriter, r *http.Request, err error) {
	setHeaders(w)
	if tooBig := new(http.MaxBytesError); errors.As(err, &tooBig) {
		writeTooLarge(w)
		return
	}
	if r.Context().Err() == nil { // a client that has gone says nothing about the worker
		slog.Error("the worker does not answer", "path", r.URL.Path, "error", err)
	}
	writeError(w, http.StatusBadGateway, "no_worker",
		"bindholed cannot reach its worker. To see why: journalctl --identifier bindholed")
}

// Forwarded lets next see what Forward passes on as if the client had connected to it. Only
// for a socket that no one but the web UI's process can use, as it believes the headers.
func Forwarded(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if local, err := netip.ParseAddrPort(r.Header.Get(serverHeader)); err == nil {
			address := net.TCPAddrFromAddrPort(local)
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, address))
		}
		r.RemoteAddr = r.Header.Get(clientHeader)
		if r.Header.Get(tlsHeader) != "" {
			r.TLS = &tls.ConnectionState{}
		}
		next.ServeHTTP(w, r)
		// An answer before the end of a request would look like a worker that has gone.
		_, _ = io.Copy(io.Discard, r.Body) // if it fails, the other side has given up
	})
}
