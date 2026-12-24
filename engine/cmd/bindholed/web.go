package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/helper"
	"bindhole/engine/internal/socket"
	"bindhole/engine/internal/tlscert"
	"bindhole/engine/internal/webui"
	"bindhole/engine/internal/worker"
)

// sockets are where the processes reach each other. systemd makes the directory.
type sockets struct {
	helper  string // takes the orders of the worker, so it is only for root
	ports   string // gives webUser the ports of the web UI
	worker  string // gets what webUser passes on
	webUser string
	// Here the sync process, as syncUser, takes what to send to other servers of a cluster.
	sync, syncUser string
	// Here the members of readerGroup run bindhole status and bindhole zones list without
	// sudo.
	reader, readerGroup string
}

var systemSockets = sockets{
	helper:      "/run/bindhole/helper.sock",
	ports:       "/run/bindhole/ports.sock",
	worker:      "/run/bindhole/worker.sock",
	webUser:     "bindhole-web",
	sync:        "/run/bindhole/sync.sock",
	syncUser:    "bindhole-sync",
	reader:      "/run/bindhole/bindhole.sock",
	readerGroup: "bindhole",
}

// runWeb serves the web UI, and passes the requests of the API on to the worker. It gets none
// of the secrets that logins are checked against.
func runWeb(ctx context.Context, at sockets) error {
	web, listeners, err := helper.ReceivePorts(ctx, at.ports)
	if err != nil {
		return err
	}
	client := worker.NewClient(at.worker)
	mux := http.NewServeMux()
	mux.Handle("/", webui.Handler())
	mux.Handle("/api/", api.Forward(client.Transport()))
	address := listeners[0].Addr()
	if web.TLSPort == "" {
		slog.Info("bindholed started", "version", version, "listen", address, "tls", false)
		return serve(ctx, []webServer{newServer(mux, listeners[0])})
	}
	if err := client.Refresh(ctx); err != nil {
		return errors.Join(fmt.Errorf("get the TLS certificate from the worker: %w", err),
			listeners[0].Close(), listeners[1].Close())
	}
	watching, stop := context.WithCancel(ctx)
	defer stop()
	go client.Watch(watching)
	slog.Info("bindholed started", "version", version, "listen", address, "tls", true)
	return serve(ctx, secure(web, client.Certificate, mux, listeners))
}

// openSocket returns a server for the socket, or none, and then these two
// commands need sudo.
func openSocket(path, group string, handler http.Handler) []webServer {
	listener, err := socket.Listen(path, group)
	if err != nil {
		slog.Warn("there is no socket for bindhole status without sudo", "error", err)
		return nil
	}
	return []webServer{newServer(handler, listener)}
}

// webServer is a server with the port that it listens on.
type webServer struct {
	*http.Server
	listener net.Listener
}

func newServer(handler http.Handler, listener net.Listener) webServer {
	return webServer{&http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// A new zone needs up to 20 seconds for the lock, and 120 for four checks.
		WriteTimeout: 3 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}, listener}
}

func (s webServer) serve() error {
	if s.TLSConfig != nil {
		return s.ServeTLS(s.listener, "", "") // the certificate is in TLSConfig
	}
	return s.Serve(s.listener)
}

// getCertificate is the GetCertificate of a tls.Config.
type getCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)

// secure has the UI on the first port, with TLS, and a redirect to it on the second one.
func secure(
	web helper.Web, cert getCertificate, ui http.Handler, listeners []net.Listener,
) []webServer {
	if web.HSTS {
		ui = strictTransport(ui)
	}
	server := newServer(ui, listeners[0])
	server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: cert}
	slog.Info("redirecting to HTTPS", "from", listeners[1].Addr())
	return []webServer{server, newServer(redirect(web.TLSPort), listeners[1])}
}

// strictTransport keeps browsers that have been here once off plain HTTP, for half a year.
func strictTransport(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=15768000")
		next.ServeHTTP(w, r)
	})
}

// stopWeb stops the web UI before the redirect, which has no running changes.
func stopWeb(ctx context.Context, servers []webServer) error {
	var failed []error
	for _, s := range servers {
		failed = append(failed, shutDown(ctx, s.Server, stopTimeout))
	}
	return errors.Join(failed...)
}

// redirect sends a browser to the same name and page at the TLS port. The API refuses: a
// program that follows a redirect would go on to send its password without TLS first.
func redirect(port string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", api.RefusePlainHTTP)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		host = net.JoinHostPort(strings.Trim(host, "[]"), port)
		target := url.URL{
			Scheme:   "https",
			Host:     strings.TrimSuffix(host, ":443"),
			Path:     r.URL.Path,
			RawPath:  r.URL.RawPath,
			RawQuery: r.URL.RawQuery,
		}
		// Temporary, as browsers cache a permanent one, even after TLS is off again.
		http.Redirect(w, r, target.String(), http.StatusTemporaryRedirect)
	})
	return mux
}

// certFiles are at a fixed place next to the config file, so that an ACME
// client can replace them.
func certFiles(configPath string) tlscert.Files {
	return tlscert.In(filepath.Join(filepath.Dir(configPath), "tls"))
}

// serverNames are what logins and a new certificate take for this server.
func serverNames(cfg config.Config) []string {
	var names []string
	if name, err := os.Hostname(); err == nil {
		names = append(names, name)
	}
	return append(names, cfg.AllowedHosts...)
}

func certNames(cfg config.Config) []string {
	names := append(serverNames(cfg), "localhost", "127.0.0.1", "::1")
	addresses, _ := net.InterfaceAddrs() // without them, the names still work
	for _, address := range addresses {
		if ip, ok := address.(*net.IPNet); ok && ip.IP.IsGlobalUnicast() {
			names = append(names, ip.IP.String())
		}
	}
	return names
}
