package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/config"
)

// freeAddress was free just now.
func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

// prepend adds top-level settings to a config file.
func prepend(t *testing.T, path, lines string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte(lines), data...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRedirect(t *testing.T) {
	for _, tc := range []struct {
		port               uint16
		host, target, want string
	}{
		{8443, "ns1:8080", "/a/b%20c?x=1&y=%2F", "https://ns1:8443/a/b%20c?x=1&y=%2F"},
		{443, "ns1", "/", "https://ns1/"},
		{8443, "[2001:db8::1]:8080", "/", "https://[2001:db8::1]:8443/"},
		{443, "[::1]", "/", "https://[::1]/"},
		{443, "192.0.2.1:80", "/api/zones", "https://192.0.2.1/api/zones"},
	} {
		req := httptest.NewRequest("GET", tc.target, nil)
		req.Host = tc.host
		rec := httptest.NewRecorder()
		redirect(tc.port).ServeHTTP(rec, req)
		if got := rec.Header().Get("Location"); rec.Code != 307 || got != tc.want {
			t.Errorf("%s: got %d to %q, want 307 to %q", tc.host, rec.Code, got, tc.want)
		}
	}
}

// startTLS runs bindholed with TLS until the test ends, and returns its
// addresses.
func startTLS(t *testing.T) (path, plain, secure string) {
	t.Helper()
	plain, secure = freeAddress(t), freeAddress(t)
	_, port, err := net.SplitHostPort(secure)
	if err != nil {
		t.Fatal(err)
	}
	path = writeConfig(t, plain)
	prepend(t, path, "tls = true\ntls_port = "+port+"\n")
	socket := filepath.Join(t.TempDir(), "notify")
	systemd, err := net.ListenPacket("unixgram", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { systemd.Close() })
	t.Setenv("NOTIFY_SOCKET", socket)

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, path) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("after the stop: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("the server does not stop")
		}
	})
	message := make([]byte, 100)
	systemd.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, _, err := systemd.ReadFrom(message); err != nil || string(message[:n]) != "READY=1" {
		t.Fatalf("the message for systemd is %q, %v", message[:n], err)
	}
	return path, plain, secure
}

// get does not follow redirects, and trusts only the roots.
func get(t *testing.T, url string, roots *x509.CertPool) *http.Response {
	t.Helper()
	client := &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunWithTLS(t *testing.T) {
	path, plain, secure := startTLS(t)
	files := certFiles(path)
	if want := filepath.Join(filepath.Dir(path), "tls", "fullchain.pem"); files.Cert != want {
		t.Errorf("the certificate is %s, want %s", files.Cert, want)
	}
	res := get(t, "http://"+plain+"/x", nil)
	if got := res.Header.Get("Location"); res.StatusCode != 307 || got != "https://"+secure+"/x" {
		t.Errorf("over plain HTTP: got %d to %q", res.StatusCode, got)
	}

	data, err := os.ReadFile(files.Cert)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(data) {
		t.Fatal("no certificate in " + files.Cert)
	}
	if res := get(t, "https://"+secure+"/api/auth/session", roots); res.StatusCode != 200 {
		t.Errorf("over TLS: got %d, want 200", res.StatusCode)
	}
}

// With TLS, the UI must never be left on plain HTTP.
func TestRunWithHalfACertificate(t *testing.T) {
	plain := freeAddress(t)
	path := writeConfig(t, plain)
	prepend(t, path, "tls = true\n")
	cert := certFiles(path).Cert
	if err := os.Mkdir(filepath.Dir(cert), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cert, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := run(t.Context(), path)
	if err == nil || !strings.Contains(err.Error(), "privkey.pem is missing") {
		t.Errorf("got %v", err)
	}
	if conn, err := net.Dial("tcp4", plain); err == nil {
		conn.Close()
		t.Error("something still listens on the plain port")
	}
}

// The options of install.sh change the config file only if the ports are free.
func TestSetUpWeb(t *testing.T) {
	listen := freeAddress(t)
	path := writeConfig(t, listen)
	var out strings.Builder
	if err := setUpWeb(path, webOptions{tls: true}).do(t.Context(), path, &out); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil || !cfg.TLS || cfg.Listen != listen || cfg.TLSPort != 8443 {
		t.Errorf("got %v, listen %s, tls %t, tls_port %d", err, cfg.Listen, cfg.TLS, cfg.TLSPort)
	}
	if !strings.Contains(out.String(), "tls = true and tls_port = 8443") {
		t.Errorf("the output is %q", out.String())
	}
}

func TestSetUpWebBusyPort(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	_, port, err := net.SplitHostPort(busy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	path := writeConfig(t, freeAddress(t))
	prepend(t, path, "tls_port = "+port+"\n")
	before := files(t, path)
	err = setUpWeb(path, webOptions{tls: true}).do(t.Context(), path, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "is unchanged") {
		t.Errorf("got %v", err)
	}
	if after := files(t, path); after != before {
		t.Errorf("the config file changed to\n%s", after)
	}
}

// A web UI for this server only must not open up.
func TestSystemPortsKeepTheHost(t *testing.T) {
	now := config.Config{Listen: "127.0.0.1:8080", TLSPort: 8443}
	got := webOptions{systemPorts: true}.apply(now)
	if got.Listen != "127.0.0.1:80" || got.TLSPort != 443 || got.TLS {
		t.Errorf("got %s, %d, %t", got.Listen, got.TLSPort, got.TLS)
	}
	if got := (webOptions{systemPorts: true, tls: true}).apply(now); !got.TLS {
		t.Error("TLS is off")
	}
}

func TestPrintPin(t *testing.T) {
	path := writeConfig(t, "127.0.0.1:8080")
	certs := certFiles(path)
	if _, err := certs.Create([]string{"ns1"}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := printPin(path).do(t.Context(), path, &out); err != nil {
		t.Fatal(err)
	}
	if pin, err := certs.Pin(); err != nil || out.String() != pin+"\n" {
		t.Errorf("got %q, want %q, %v", out.String(), pin, err)
	}
}

func TestSocket(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	group, err := user.LookupGroupId(me.Gid)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bindhole.sock")
	first, err := listenSocket(path, group.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// As after a crash, the socket of the first one is still there.
	second, err := listenSocket(path, group.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode(); mode&fs.ModeSocket == 0 || mode.Perm() != 0o660 {
		t.Errorf("the mode is %v", mode)
	}
	server := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, r.Method+" "+r.URL.Path, http.StatusTeapot)
	}), second)
	go func() { _ = server.serve() }() // It returns http.ErrServerClosed after Close.
	defer server.Close()
	var out strings.Builder
	err = ask(t.Context(), path, "info", &out)
	if err != nil || out.String() != "GET /api/info\n\n418" {
		t.Errorf("ask printed %q, %v", out.String(), err)
	}
	if err := ask(t.Context(), path+".gone", "info", &out); err == nil {
		t.Error("there is an answer without a socket")
	}
	if servers := openSocket(path, "no-such-group", http.NotFoundHandler()); servers != nil {
		t.Error("there is a socket without its group")
	}
}
