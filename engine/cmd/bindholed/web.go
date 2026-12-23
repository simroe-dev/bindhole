package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"bindhole/engine/internal/config"
	"bindhole/engine/internal/tlscert"
	"bindhole/engine/internal/worker"
)

// Through socketPath, the members of socketGroup run bindhole status and bindhole zones list
// without sudo. The process of the web UI, which runs as frontUser, reaches the worker at
// workerSocket. systemd makes the directory of both.
const (
	socketPath   = "/run/bindhole/bindhole.sock"
	socketGroup  = "bindhole"
	workerSocket = "/run/bindhole/worker.sock"
	frontUser    = "bindhole-web"
)

// openSocket returns a server for the socket, or none, and then these two
// commands need sudo.
func openSocket(path, group string, handler http.Handler) []webServer {
	listener, err := listenSocket(path, group)
	if err != nil {
		slog.Warn("there is no socket for bindhole status without sudo", "error", err)
		return nil
	}
	return []webServer{newServer(handler, listener)}
}

// listenFront listens for the process of the web UI, which runs as the user name. The worker
// believes what it says about its clients, so only that user and root may connect.
func listenFront(path, name string) (net.Listener, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, fmt.Errorf("the user of the web UI: %w", err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("user %s: %w", name, err)
	}
	group, err := user.LookupGroupId(u.Gid)
	if err != nil {
		return nil, err
	}
	listener, err := listenSocket(path, group.Name)
	if err != nil {
		return nil, err
	}
	return worker.Only(listener, 0, uint32(uid)), nil
}

// listenSocket listens at path for root and the members of group.
func listenSocket(path, group string) (*net.UnixListener, error) {
	g, err := user.LookupGroup(group)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return nil, fmt.Errorf("group %s: %w", group, err)
	}
	// A bindholed that was killed leaves its socket behind.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// Until then only root may connect, as the umask of the unit takes the
	// right to write from others.
	if err := errors.Join(os.Chown(path, -1, gid), os.Chmod(path, 0o660)); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	return listener, nil
}

// ask prints what bindholed answers for path on socket, and then the HTTP status.
// The bindhole command asks like this and not with curl, as AppArmor profiles can
// keep curl from the socket.
func ask(ctx context.Context, socket, path string, out io.Writer) error {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
	}
	client := http.Client{Transport: transport, Timeout: 200 * time.Second}
	address := "http://localhost/api/" + path
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, response.Body)
	if err == nil {
		_, err = fmt.Fprintf(out, "\n%d", response.StatusCode)
	}
	return errors.Join(err, response.Body.Close())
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

// openWeb opens the ports of the web UI. The first server has the UI. With TLS,
// a second one redirects from Listen to it.
func openWeb(at worker.Settings, cert getCertificate, handler http.Handler) ([]webServer, error) {
	listener, err := listen(at.Listen)
	if err != nil {
		return nil, err
	}
	if at.TLSListen == "" {
		return []webServer{newServer(handler, listener)}, nil
	}
	_, port, err := net.SplitHostPort(at.TLSListen)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	secure, err := listen(at.TLSListen)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	server := newServer(handler, secure)
	server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: cert}
	slog.Info("redirecting to HTTPS", "from", listener.Addr())
	return []webServer{server, newServer(redirect(port), listener)}, nil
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
func redirect(port string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
