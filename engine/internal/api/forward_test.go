package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// front returns the handler of the web process, for a worker with these options.
func front(t *testing.T, o Options) http.Handler {
	t.Helper()
	worker := httptest.NewServer(Forwarded(New(o)))
	t.Cleanup(worker.Close)
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "tcp", worker.Listener.Addr().String())
	}
	return Forward(&http.Transport{DialContext: dial, DisableKeepAlives: true})
}

// All of a session works through both processes.
func TestForward(t *testing.T) {
	named := &fakeNamed{}
	o := options(t)
	o.Named = named
	srv := httptest.NewServer(front(t, o))
	defer srv.Close()
	c := newClient(t, srv)
	c.expect(401, "unauthorized", "POST", "/api/bind/reload", "")
	c.expect(401, "wrong_password", "POST", "/api/auth", `{"password":"wrong"}`)
	c.mustLogin(testPassword)
	c.expect(200, "", "GET", "/api/info?x=1", "")
	c.expect(403, "csrf", "POST", "/api/bind/reload", "", "X-CSRF-Token", "wrong")
	if named.calls != nil {
		t.Fatalf("named got %q", named.calls)
	}
	c.expect(204, "", "POST", "/api/bind/reload", "")
	c.expect(204, "", "DELETE", "/api/auth", "")
	c.expect(401, "unauthorized", "GET", "/api/info", "")
	c.expect(200, "", "GET", "/api/info", "", "Authorization", "Bearer "+testToken)
	res := c.expect(404, "not_found", "GET", "/api/nothing", "")
	if res.header.Get("Cache-Control") != "no-store" {
		t.Error("the answer may be cached")
	}
}

// The worker decides by the addresses and the TLS that the web process sees, whatever a
// client says about them.
func TestForwardedConnection(t *testing.T) {
	const server, other = "192.0.2.1:8080", "192.0.2.7:40000"
	for _, tc := range []struct {
		name, client string
		header       []string
		status       int
	}{
		{"from the server itself", "192.0.2.1:40000", nil, 200},
		{"over loopback", "127.0.0.1:40000", nil, 200},
		{"from elsewhere", other, nil, 403},
		{"with a made-up client", other, []string{clientHeader, "127.0.0.1:1"}, 403},
		{"with a made-up server", other, []string{serverHeader, "192.0.2.7:1"}, 403},
		// A proxy drops the headers that Connection names.
		{"with headers to drop", other, []string{"Connection", clientHeader + ", " + serverHeader}, 403},
	} {
		local := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(server))
		ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, local)
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/info", nil)
		r.RemoteAddr = tc.client
		r.Header.Set("Authorization", "Bearer "+testToken)
		for i := 0; i < len(tc.header); i += 2 {
			r.Header.Set(tc.header[i], tc.header[i+1])
		}
		w := httptest.NewRecorder()
		front(t, options(t)).ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s: got %d %s, want %d", tc.name, w.Code, w.Body, tc.status)
		}
	}
}

func TestForwardedTLS(t *testing.T) {
	for scheme, secure := range map[string]bool{"http": false, "https": true} {
		body := strings.NewReader(`{"password":"` + testPassword + `"}`)
		r := httptest.NewRequestWithContext(t.Context(), "POST", scheme+"://192.0.2.1/api/auth", body)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(tlsHeader, "made up")
		w := httptest.NewRecorder()
		front(t, options(t)).ServeHTTP(w, r)
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Secure != secure {
			t.Errorf("%s: got %d and %v, want Secure %t", scheme, w.Code, cookies, secure)
		}
	}
}

// The worker refuses these before it has read them, which must not look like a worker that
// does not answer.
func TestForwardLargeRequests(t *testing.T) {
	srv := httptest.NewServer(front(t, options(t)))
	defer srv.Close()
	c := newClient(t, srv)
	body := func(size int) string { return `{"password":"` + strings.Repeat("x", size) + `"}` }
	for range 20 { // it would be a race
		c.expect(401, "unauthorized", "POST", "/api/zones", body(maxNewZoneSize/2))
		c.expect(413, "too_large", "POST", "/api/auth", body(maxNewZoneSize/2))
		c.expect(413, "too_large", "POST", "/api/zones", body(maxNewZoneSize))
	}
}

func TestForwardWithoutWorker(t *testing.T) {
	dial := func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }
	srv := httptest.NewServer(Forward(&http.Transport{DialContext: dial}))
	defer srv.Close()
	res := newClient(t, srv).expect(502, "no_worker", "GET", "/api/info", "")
	if res.header.Get("Cache-Control") != "no-store" {
		t.Error("the answer may be cached")
	}
}

// Behind a proxy on this server, the token would else work for all its clients.
func TestForwardKeepsProxyHeaders(t *testing.T) {
	handler := front(t, options(t))
	for header, status := range map[string]int{"": 200, "X-Forwarded-For": 403, "Via": 403} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/info", nil)
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("Authorization", "Bearer "+testToken)
		if header != "" {
			r.Header.Set(header, "192.0.2.7")
		}
		w := httptest.NewRecorder()
		if handler.ServeHTTP(w, r); w.Code != status {
			t.Errorf("%q: got %d %s, want %d", header, w.Code, w.Body, status)
		}
	}
}
