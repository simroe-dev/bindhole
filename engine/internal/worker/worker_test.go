package worker

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/tlscert"
)

// serve runs s at a socket that the users uids may connect to.
func serve(t *testing.T, s *Server, uids ...uint32) (client *Client, stop func()) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "worker.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go func() { _ = server.Serve(Only(listener, uids...)) }() // It ends with Close.
	// Close can only report what the listener says, which no test needs.
	stop = func() { _ = server.Close() }
	t.Cleanup(stop)
	return NewClient(socket), stop
}

func me() uint32 { return uint32(os.Getuid()) }

func TestSettingsAndPassword(t *testing.T) {
	cfg := config.Config{Listen: "127.0.0.1:8080", AllowedHosts: []string{"ns1.example.net"}}
	cfg.Auth.SessionTimeout = 1800e9
	var saved []string
	var failure error
	s := &Server{
		Settings: Settings{Config: cfg, Hosts: []string{"ns1"}, Token: "the-token"},
		SavePassword: func(hash auth.Hash) error {
			saved = append(saved, hash.String())
			return failure
		},
		API: http.NotFoundHandler(),
	}
	client, _ := serve(t, s, me())

	got, err := client.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != "the-token" || !slices.Equal(got.Hosts, []string{"ns1"}) ||
		got.Config.Listen != cfg.Listen || got.Config.Auth.SessionTimeout != cfg.Auth.SessionTimeout {
		t.Errorf("the settings are %+v", got)
	}
	if got.Config.Auth.PasswordHash.IsSet() {
		t.Error("there is a password without one")
	}

	hash := auth.NewHash("correct horse")
	if err := client.SavePassword(hash); err != nil {
		t.Fatal(err)
	}
	got, err = client.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	kept := got.Config.Auth.PasswordHash
	if !kept.Matches("correct horse") || !slices.Equal(saved, []string{hash.String()}) {
		t.Errorf("saved %q, and the settings have %q", saved, kept)
	}

	// Neither a failure nor a request without a hash changes what the settings have.
	failure = errors.New("disk full")
	if err := client.SavePassword(auth.NewHash("battery staple")); err == nil ||
		!strings.Contains(err.Error(), "disk full") {
		t.Errorf("with a failure: got %v", err)
	}
	failure = nil
	err = client.SavePassword(auth.Hash{})
	if err == nil || !strings.Contains(err.Error(), "no password hash") {
		t.Errorf("without a hash: got %v", err)
	}
	got, err = client.Settings(t.Context())
	if err != nil || !got.Config.Auth.PasswordHash.Matches("correct horse") || len(saved) != 2 {
		t.Errorf("after the failures: %v, saved %d times", err, len(saved))
	}
}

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
	if got := name(); got != "first.test" {
		t.Errorf("the certificate is for %q", got)
	}
	// A renewal is used at once.
	for _, path := range []string{files.Cert, files.Key} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	create("second.test")
	if got := name(); got != "second.test" {
		t.Errorf("after the renewal, the certificate is for %q", got)
	}
	// And the last one stays while the worker is away.
	stop()
	if got := name(); got != "second.test" {
		t.Errorf("without the worker, the certificate is for %q", got)
	}
}

func TestNoCertificate(t *testing.T) {
	client, _ := serve(t, &Server{
		Certificate: func() (*tls.Certificate, error) { return nil, errors.New("cannot read it") },
		API:         http.NotFoundHandler(),
	}, me())
	cert, err := client.Certificate(nil)
	if err == nil || !strings.Contains(err.Error(), "cannot read it") {
		t.Errorf("got %v, %v", cert, err)
	}
	client, _ = serve(t, &Server{API: http.NotFoundHandler()}, me())
	if cert, err := client.Certificate(nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("without TLS: got %v, %v", cert, err)
	}
}

func TestOnlyTheAllowedUsers(t *testing.T) {
	var called bool
	api := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })
	client, _ := serve(t, &Server{API: api, Settings: Settings{Token: "secret"}}, me()+1)
	if got, err := client.Settings(context.Background()); err == nil {
		t.Errorf("another user gets %+v", got)
	}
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
