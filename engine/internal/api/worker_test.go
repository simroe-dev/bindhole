package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// seen is a request that reached the worker.
type seen struct {
	request string
	header  http.Header
}

// fakeWorker returns what Forward needs to reach it, and what it got.
func fakeWorker(t *testing.T) (*httptest.Server, *[]seen) {
	t.Helper()
	got := &[]seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = append(*got, seen{r.Method + " " + r.URL.RequestURI(), r.Header.Clone()})
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func forwardTo(t *testing.T, worker *httptest.Server) *client {
	t.Helper()
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "tcp", worker.Listener.Addr().String())
	}
	o := options(t)
	o.Worker = Forward(&http.Transport{DialContext: dial, DisableKeepAlives: true})
	return newClient(t, serve(t, o))
}

// Only what is authorized reaches the worker, and without the token or the session.
func TestForward(t *testing.T) {
	worker, got := fakeWorker(t)
	c := forwardTo(t, worker)
	c.expect(401, "unauthorized", "POST", "/api/bind/reload", "")
	c.expect(401, "unauthorized", "GET", "/api/zones", "", "Authorization", "Bearer wrong")
	c.mustLogin(testPassword)
	c.expect(403, "csrf", "POST", "/api/bind/reload", "", "X-CSRF-Token", "wrong")
	if len(*got) != 0 {
		t.Fatalf("the worker got %v", *got)
	}

	c.expect(204, "", "POST", "/api/bind/reload?x=1", "", ClientHeader, "192.0.2.66:1")
	c.expect(204, "", "GET", "/api/zones/a.example", "", "Authorization", "Bearer "+testToken)
	want := []string{"POST /api/bind/reload?x=1", "GET /api/zones/a.example"}
	var requests []string
	for _, s := range *got {
		requests = append(requests, s.request)
		for _, name := range []string{"Authorization", "Cookie", "X-CSRF-Token"} {
			if value := s.header.Get(name); value != "" {
				t.Errorf("%s: the worker got %s: %s", s.request, name, value)
			}
		}
		// The client cannot say itself where it is from.
		values := s.header.Values(ClientHeader)
		if len(values) != 1 {
			t.Fatalf("%s: the client is %q", s.request, values)
		}
		if host, _, err := net.SplitHostPort(values[0]); err != nil || host != "127.0.0.1" {
			t.Errorf("%s: the client is %q, %v", s.request, values[0], err)
		}
	}
	if !slices.Equal(requests, want) {
		t.Errorf("the worker got %q, want %q", requests, want)
	}
}

func TestForwardWithoutWorker(t *testing.T) {
	worker, _ := fakeWorker(t)
	worker.Close()
	c := forwardTo(t, worker)
	res := c.expect(502, "no_worker", "GET", "/api/info", "", "Authorization", "Bearer "+testToken)
	if res.header.Get("Cache-Control") != "no-store" {
		t.Error("the answer may be cached")
	}
}

// The worker takes every request for authorized, but logins are not with it.
func TestNewWorker(t *testing.T) {
	handler := NewWorker(options(t))
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/zones", 200},
		{"POST", "/api/bind/reload", 204},
		{"POST", "/api/auth", 404},
		{"GET", "/api/auth/session", 404},
		{"PUT", "/api/auth/password", 404},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s %s: got %d %s, want %d", tc.method, tc.path, w.Code, w.Body, tc.status)
		}
	}
}
