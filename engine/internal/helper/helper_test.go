package helper

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/socket"
)

// testHash has the lowest cost, to keep the tests fast.
const testHash = "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHRzb21lc2FsdA$bIKRw3Ua1pluirFy81fnppmR01EnUxY3hLEBwbWxBG8"

func serve(t *testing.T, server *Server) *Client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "helper.sock")
	listener, err := socket.Listen(path, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: server.Handler()}
	go func() { _ = srv.Serve(listener) }() // It ends with Close.
	t.Cleanup(func() { _ = srv.Close() })   // It can only report what the listener says.
	return NewClient(path)
}

func TestRestart(t *testing.T) {
	restarts := make(chan struct{}, 2)
	reason := errors.New("named.service failed")
	client := serve(t, &Server{Restart: func(context.Context) error {
		restarts <- struct{}{}
		if len(restarts) == 1 {
			return nil
		}
		return reason
	}})
	if err := client.Restart(t.Context()); err != nil {
		t.Error(err)
	}
	// The user has to learn why the restart failed.
	if err := client.Restart(t.Context()); err == nil || err.Error() != reason.Error() {
		t.Errorf("got %v, want %v", err, reason)
	}
}

func TestSavePassword(t *testing.T) {
	saved := make(chan string, 1)
	client := serve(t, &Server{SavePassword: func(role auth.Role, hash auth.Hash) error {
		saved <- string(role) + " " + hash.String()
		return nil
	}})
	var hash auth.Hash
	if err := hash.UnmarshalText([]byte(testHash)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		role auth.Role
		hash auth.Hash
		want string // empty: refused
	}{
		{auth.Admin, hash, "admin " + testHash},
		{auth.Viewer, hash, "viewer " + testHash},
		{auth.Viewer, auth.Hash{}, "viewer "},
		{auth.Admin, auth.Hash{}, ""}, // nobody could log in any more
		{"root", hash, ""},
	} {
		err := client.SavePassword(t.Context(), tc.role, tc.hash)
		if tc.want == "" {
			if err == nil {
				t.Errorf("%s %s: no error", tc.role, tc.hash)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.role, err)
			continue
		}
		if got := <-saved; got != tc.want {
			t.Errorf("saved %q, want %q", got, tc.want)
		}
	}
}

func TestReplaceFile(t *testing.T) {
	dir := t.TempDir()
	path, other := filepath.Join(dir, "named.conf"), filepath.Join(dir, "other.conf")
	missing := filepath.Join(dir, "named.conf.bindhole")
	for _, name := range []string{path, other} {
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	client := serve(t, &Server{Files: []string{path, missing}})
	check := func(what, name, old, want string, ok bool) {
		t.Helper()
		if err := client.ReplaceFile(t.Context(), name, old, "new"); (err == nil) != ok {
			t.Errorf("%s: got %v", what, err)
		}
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s: the file has %q, %v", what, got, err)
		}
	}
	check("replace", path, "old", "new", true)
	check("someone else was faster", path, "old", "new", false)
	check("not a file of BIND", other, "old", "old", false)
	check("a missing file", missing, "", "new", true)
}

func listenUnix(t *testing.T) (path string, listener net.Listener) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "ports.sock")
	listener, err := socket.Listen(path, "")
	if err != nil {
		t.Fatal(err)
	}
	return path, listener
}

// stopped closes the listener, and wants ServePorts to end without an error.
func stopped(t *testing.T, listener net.Listener, serving <-chan error) {
	t.Helper()
	if err := errors.Join(listener.Close(), <-serving); err != nil {
		t.Error(err)
	}
}

func TestPorts(t *testing.T) {
	path, listener := listenUnix(t)
	addresses := make(chan string, maxPorts)
	open := func() (Web, []*net.TCPListener, error) {
		var opened []*net.TCPListener
		for range maxPorts {
			l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				return Web{}, opened, err
			}
			opened = append(opened, l)
			addresses <- l.Addr().String()
		}
		return Web{TLSPort: "8443", HSTS: true}, opened, nil
	}
	serving := make(chan error, 1)
	go func() { serving <- ServePorts(listener, open) }()
	web, listeners, err := ReceivePorts(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if web != (Web{TLSPort: "8443", HSTS: true}) {
		t.Errorf("got %+v", web)
	}
	for _, l := range listeners {
		if got, want := l.Addr().String(), <-addresses; got != want {
			t.Errorf("got the port %s, want %s", got, want)
		}
	}

	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "it works") // the client below notices a failure
	})}
	go func() { _ = server.Serve(listeners[0]) }() // It ends with Close.
	defer server.Close()
	defer listeners[1].Close()
	res, err := http.Get("http://" + listeners[0].Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, err := io.ReadAll(res.Body); err != nil || string(body) != "it works" {
		t.Errorf("the port answers %q, %v", body, err)
	}
	stopped(t, listener, serving)
}

func TestPortsFail(t *testing.T) {
	path, listener := listenUnix(t)
	serving := make(chan error, 1)
	go func() {
		serving <- ServePorts(listener, func() (Web, []*net.TCPListener, error) {
			return Web{}, nil, errors.New("address already in use")
		})
	}()
	_, _, err := ReceivePorts(t.Context(), path)
	if err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Errorf("got %v", err)
	}
	stopped(t, listener, serving)
	if _, _, err := ReceivePorts(t.Context(), path); err == nil {
		t.Error("there are ports without a helper")
	}
}
