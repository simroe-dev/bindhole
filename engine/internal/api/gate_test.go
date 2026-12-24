package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"bindhole/engine/internal/auth"
)

const viewerPassword = "only looking"

func withViewer(t *testing.T) Options {
	t.Helper()
	o := options(t)
	o.ViewerPassword = auth.NewHash(viewerPassword)
	return o
}

// Whatever changes something needs an admin, also routes that someone adds later.
func TestViewerOnlyLooks(t *testing.T) {
	o := withViewer(t)
	c := newClient(t, serve(t, o))
	c.mustLogin(viewerPassword)
	if role := c.parseSession(c.send("GET", "/api/auth/session", "")).Session.Role; role != auth.Viewer {
		t.Errorf("the role is %q", role)
	}
	for _, rt := range newServer(o).routes() {
		reads := rt.pattern[:4] == "GET "
		ends := rt.pattern == "DELETE /api/auth" || rt.pattern == "POST /api/auth"
		// Other servers prove who they are by sealed messages.
		peers := rt.pattern == "POST /api/cluster/join" || rt.pattern == "POST /api/cluster/sync"
		if (rt.access == admin) == (reads || ends || peers) {
			t.Errorf("%s has the access %d", rt.pattern, rt.access)
		}
	}
	c.expect(200, "", "GET", "/api/zones", "")
	c.expect(403, "viewer", "POST", "/api/bind/reload", "")
	c.expect(403, "viewer", "DELETE", "/api/zones/example.test", "")
	c.expect(403, "viewer", "PUT", "/api/auth/password",
		`{"password":"battery staple","current_password":"only looking"}`)
	c.expect(204, "", "DELETE", "/api/auth", "")
	c.mustLogin(testPassword)
	c.expect(204, "", "POST", "/api/bind/reload", "")
}

func TestViewerGetsNoReason(t *testing.T) {
	o := withViewer(t)
	o.Zones.Dir = "/dev/null"
	c := newClient(t, serve(t, o))
	c.mustLogin(viewerPassword)
	res := c.expect(500, "internal_error", "GET", "/api/zones", "")
	if strings.Contains(res.body, "/dev/null") || !strings.Contains(res.body, "Its log says why.") {
		t.Errorf("a viewer got %s", res.body)
	}
	c.mustLogin(testPassword)
	res = c.expect(500, "internal_error", "GET", "/api/zones", "")
	if !strings.Contains(res.body, "/dev/null") {
		t.Errorf("the admin got %s", res.body)
	}
}

func TestViewerPassword(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	set := func(status int, key, body string) {
		t.Helper()
		c.expect(status, key, "PUT", "/api/auth/password", body, "Authorization", "Bearer "+testToken)
	}
	set(400, "bad_role", `{"role":"root","password":"battery staple"}`)
	set(400, "password_too_short", `{"role":"viewer","password":"short"}`)
	// With the same password, each login of the viewer would be one of the admin.
	set(400, "same_password", `{"role":"viewer","password":"correct horse"}`)
	set(204, "", `{"role":"viewer","password":"only looking"}`)
	set(400, "same_password", `{"password":"only looking"}`)
	c.mustLogin(viewerPassword)
	set(204, "", `{"role":"viewer","password":""}`)
	c.expect(401, "unauthorized", "GET", "/api/info", "") // its session has ended
	if res := c.login(viewerPassword); res.status != 401 {
		t.Errorf("a login without a viewer: got %d", res.status)
	}
	c.mustLogin(testPassword)
}

// A dashboard that asks by itself must not keep a session alive, but still gets answers.
func TestBackgroundRequests(t *testing.T) {
	s := newServer(options(t))
	sess := s.sessions.Start(auth.Admin)
	ask := func(background string) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/info", nil)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: sess.ID})
		r.Header.Set("X-Background", background)
		w := httptest.NewRecorder()
		if s.ServeHTTP(w, r); w.Code != 200 {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	ask("1")
	if now, ok := s.sessions.Peek(sess.ID); !ok || !now.Expires.Equal(sess.Expires) {
		t.Errorf("the session ends at %v, not %v", now.Expires, sess.Expires)
	}
	ask("")
	if now, ok := s.sessions.Peek(sess.ID); !ok || !now.Expires.After(sess.Expires) {
		t.Errorf("the session still ends at %v", now.Expires)
	}
}

func TestBehindProxy(t *testing.T) {
	const proxy = "127.0.0.1"
	for _, tc := range []struct {
		name, peer string
		header     http.Header
		client     string
		local, tls bool
	}{
		{"no proxy", proxy, nil, proxy, true, false},
		{"a proxy that is not trusted", "192.0.2.9", http.Header{forwardedFor: {"127.0.0.1"}}, "192.0.2.9", false, false},
		{"a trusted one", proxy, http.Header{forwardedFor: {"192.0.2.7"}, forwardedProto: {"https"}}, "192.0.2.7", false, true},
		{"a client that lies", proxy, http.Header{forwardedFor: {"127.0.0.1, 192.0.2.7"}}, "192.0.2.7", false, false},
		{"two proxies", proxy, http.Header{forwardedFor: {"192.0.2.7", "10.1.2.3"}}, "192.0.2.7", false, false},
		// Such a proxy must not give the rights of this host to all its clients.
		{"another header", proxy, http.Header{"Via": {"1.1 proxy"}}, proxy, false, false},
		{"nonsense", proxy, http.Header{forwardedFor: {"nonsense"}}, proxy, false, false},
	} {
		o := options(t)
		o.Proxies = []netip.Prefix{netip.MustParsePrefix(proxy + "/32"), netip.MustParsePrefix("10.0.0.0/8")}
		server := &net.TCPAddr{IP: net.ParseIP(proxy), Port: 8080}
		ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, server)
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/info", nil)
		r.RemoteAddr = tc.peer + ":40000"
		if tc.header != nil {
			r.Header = tc.header
		}
		got := newGate(o).behindProxy(r)
		client, local, tls := clientAddr(got).String(), fromThisHost(got), got.TLS != nil
		if client != tc.client || local != tc.local || tls != tc.tls {
			t.Errorf("%s: got %s, from this host: %t, TLS: %t", tc.name, client, local, tls)
		}
	}
}

// All who log in have to see what named does not use yet.
func TestPendingChanges(t *testing.T) {
	c, _ := zoneClient(t)
	pending := func(want string) {
		t.Helper()
		if got := get[struct{ Pending string }](c, "/api/info").Pending; got != want {
			t.Errorf("pending is %q, want %q", got, want)
		}
	}
	pending("")
	c.expect(200, "", "PUT", "/api/config/named", `{"options":{"recursion":true}}`)
	pending("reconfig")
	c.expect(201, "", "POST", "/api/zones/example.test/records", `{"name":"new","type":"A","data":["192.0.2.9"]}`)
	pending("reload")
	c.expect(204, "", "POST", "/api/bind/reconfig", "")
	pending("reload")
	c.expect(204, "", "POST", "/api/bind/reload", "")
	pending("")
}

// A viewer login must not give a guesser of the admin password its attempts back.
func TestViewerDoesNotResetLoginLimit(t *testing.T) {
	c := newClient(t, serve(t, withViewer(t)))
	for range 4 { // one short of the burst
		if res := c.login("wrong"); res.status != 401 {
			t.Fatalf("got %d %s", res.status, res.body)
		}
	}
	if res := c.login(viewerPassword); res.status != 200 {
		t.Fatalf("viewer login: got %d %s", res.status, res.body)
	}
	if res := c.login("wrong"); res.status != 429 {
		t.Errorf("the viewer login reset the limit: got %d %s", res.status, res.body)
	}
}
