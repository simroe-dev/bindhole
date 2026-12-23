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
	"strconv"
	"strings"
	"time"

	"bindhole/engine/internal/config"
	"bindhole/engine/internal/tlscert"
)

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

// openWeb opens the ports of the web UI. The first server has the UI. With TLS,
// a second one redirects from listen to it.
func openWeb(cfg config.Config, configPath string, handler http.Handler) ([]webServer, error) {
	listener, err := listen(cfg.Listen)
	if err != nil {
		return nil, err
	}
	if !cfg.TLS {
		return []webServer{newServer(handler, listener)}, nil
	}
	secure, err := openTLS(cfg, certFiles(configPath), handler)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	slog.Info("redirecting to HTTPS", "from", listener.Addr())
	return []webServer{secure, newServer(redirect(cfg.TLSPort), listener)}, nil
}

// openTLS creates a self-signed certificate first, if there is none.
func openTLS(cfg config.Config, files tlscert.Files, handler http.Handler) (webServer, error) {
	created, err := files.Create(certNames(cfg))
	if err != nil {
		return webServer{}, fmt.Errorf("TLS certificate: %w", err)
	}
	if created {
		slog.Info("created a self-signed TLS certificate", "file", files.Cert)
	}
	loader, err := tlscert.Load(files)
	if err != nil {
		return webServer{}, fmt.Errorf("TLS certificate: %w", err)
	}
	listener, err := listen(cfg.TLSAddress())
	if err != nil {
		return webServer{}, err
	}
	server := newServer(handler, listener)
	server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: loader.Certificate}
	return server, nil
}

// stopWeb stops the web UI before the redirect, which has no running changes.
func stopWeb(ctx context.Context, servers []webServer) error {
	var failed []error
	for _, s := range servers {
		failed = append(failed, shutDown(ctx, s.Server, stopTimeout))
	}
	return errors.Join(failed...)
}

// redirect sends a browser to the same name and page at the TLS port.
func redirect(port uint16) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		host = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(int(port)))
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
