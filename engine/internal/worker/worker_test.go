package worker

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bindhole/engine/internal/socket"
	"bindhole/engine/internal/tlscert"
)

// serve runs s at a socket that the users uids may connect to.
func serve(t *testing.T, s *Server, uids ...uint32) (client *Client, stop func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go func() { _ = server.Serve(socket.Only(listener, uids...)) }() // It ends with Close.
	// Close can only report what the listener says, which no test needs.
	stop = func() { _ = server.Close() }
	t.Cleanup(stop)
	return NewClient(path), stop
}

func me() uint32 { return uint32(os.Getuid()) }

func TestCertificate(t *testing.T) {
	files := tlscert.In(t.TempDir())
	create := func(name string) {
		t.Helper()
		if _, err := files.Create([]string{name}); err != nil {
			t.Fatal(err)
		}
	}
	create("first.test")
	loader, err := tlscert.Load(files)
	if err != nil {
		t.Fatal(err)
	}
	client, stop := serve(t, &Server{
		Certificate: func() (*tls.Certificate, error) { return loader.Certificate(nil) },
		API:         http.NotFoundHandler(),
	}, me())
	name := func() string {
		t.Helper()
		cert, err := client.Certificate(nil)
		if err != nil {
			t.Fatal(err)
		}
		return cert.Leaf.Subject.CommonName
	}
	if cert, err := client.Certificate(nil); err == nil {
		t.Errorf("before the first refresh, there is %v", cert)
	}
	if err := client.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := name(); got != "first.test" {
		t.Errorf("the certificate is for %q", got)
	}
	for _, path := range []string{files.Cert, files.Key} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	create("second.test")
	if got := name(); got != "first.test" {
		t.Errorf("a handshake asked the worker, and got %q", got)
	}
	if err := client.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := name(); got != "second.test" {
		t.Errorf("after the renewal, the certificate is for %q", got)
	}
	// And the last one stays while the worker is away.
	stop()
	if err := client.Refresh(t.Context()); err == nil {
		t.Error("a refresh works without the worker")
	}
	if got := name(); got != "second.test" {
		t.Errorf("without the worker, the certificate is for %q", got)
	}
}

func TestNoCertificate(t *testing.T) {
	client, _ := serve(t, &Server{
		Certificate: func() (*tls.Certificate, error) { return nil, errors.New("cannot read it") },
		API:         http.NotFoundHandler(),
	}, me())
	if err := client.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "cannot read it") {
		t.Errorf("got %v", err)
	}
	client, _ = serve(t, &Server{API: http.NotFoundHandler()}, me())
	if err := client.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("without TLS: got %v", err)
	}
}

func TestOnlyTheAllowedUsers(t *testing.T) {
	var called bool
	api := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })
	client, _ := serve(t, &Server{API: api}, me()+1)
	req := httptest.NewRequest("POST", "http://worker/api/bind/reload", nil)
	req.RequestURI = ""
	if res, err := client.Transport().RoundTrip(req); err == nil {
		res.Body.Close()
		t.Error("another user reaches the API")
	}
	if called {
		t.Error("the API got a request")
	}
}
