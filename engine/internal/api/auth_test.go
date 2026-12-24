package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/auth"
)

func TestLoginAndLogout(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	if res := c.send("GET", "/api/auth/session", ""); res.status != 200 || res.body != `{"session":{"valid":false}}`+"\n" {
		t.Errorf("before the login: got %d %s", res.status, res.body)
	}

	res := c.login(testPassword)
	if res.status != 200 {
		t.Fatalf("login: got %d %s", res.status, res.body)
	}
	cookies := (&http.Response{Header: res.header}).Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got cookies %v, want one", cookies)
	}
	cookie := cookies[0]
	// Over plain HTTP a browser would not keep a Secure cookie.
	if !cookie.HttpOnly || cookie.Secure || cookie.SameSite != http.SameSiteStrictMode ||
		cookie.Path != "/api/" || cookie.Domain != "" {
		t.Errorf("the cookie is %s", cookie)
	}
	if strings.Contains(res.body, cookie.Value) {
		t.Error("the answer repeats the session ID, so scripts can read it")
	}
	got := c.parseSession(res).Session
	if !got.Valid || got.CSRF == "" || got.CSRF == cookie.Value || got.Validity != 1800 {
		t.Errorf("the session is %+v", got)
	}

	// After a page load, the UI asks for the session again.
	if again := c.parseSession(c.send("GET", "/api/auth/session", "")).Session; again != got {
		t.Errorf("the session is now %+v, want %+v", again, got)
	}
	c.expect(200, "", "GET", "/api/info", "")

	res = c.expect(204, "", "DELETE", "/api/auth", "")
	if set := res.header.Get("Set-Cookie"); !strings.Contains(set, "Max-Age=0") {
		t.Errorf("logout sends the cookie %q, which does not delete it", set)
	}
	c.expect(400, "no_session", "DELETE", "/api/auth", "", "Authorization", "Bearer "+testToken)
	// The browser has dropped the cookie, but a thief of it would not.
	c.expect(401, "unauthorized", "GET", "/api/info", "", "Cookie", cookieName+"="+cookie.Value)
}

// With TLS, a browser must never send the cookie over plain HTTP.
func TestCookieIsSecureWithTLS(t *testing.T) {
	srv := httptest.NewTLSServer(New(options(t)))
	t.Cleanup(srv.Close)
	c := newClient(t, srv)
	c.http.Transport = srv.Client().Transport
	res := c.login(testPassword)
	cookies := (&http.Response{Header: res.header}).Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("got %d %v", res.status, cookies)
	}
	c.expect(200, "", "GET", "/api/info", "") // the cookie comes back over TLS
}

func TestLoginRejects(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	for _, tc := range []struct {
		status                 int
		key, body, contentType string
	}{
		{401, "wrong_password", `{"password":"wrong"}`, "application/json"},
		{401, "wrong_password", `{}`, "application/json"},
		{415, "not_json", `{"password":"correct horse"}`, "text/plain"}, // what other sites can send
		{415, "not_json", `password=correct+horse`, "application/x-www-form-urlencoded"},
		{400, "bad_json", `{"password":"correct horse"`, "application/json"},
		{400, "bad_json", `{"password":"correct horse"} {}`, "application/json"},
		{400, "bad_json", `{"password":"correct horse"}}`, "application/json"},
		{400, "bad_json", `{"password":"correct horse","user":"admin"}`, "application/json"},
		{400, "bad_json", `{"password":12345678}`, "application/json"},
		{413, "too_large", `{"password":"` + strings.Repeat("x", maxBodySize) + `"}`, "application/json"},
	} {
		res := c.expect(tc.status, tc.key, "POST", "/api/auth", tc.body, "Content-Type", tc.contentType)
		if res.header.Get("Set-Cookie") != "" {
			t.Errorf("%.40s: a failed login sets a cookie", tc.body)
		}
	}
	c.expect(200, "", "POST", "/api/auth", `{"password":"correct horse"}`, "Content-Type", "application/json; charset=utf-8")
}

func TestLoginLimit(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	for range 4 {
		if res := c.login("wrong"); res.status != 401 {
			t.Fatalf("got %d %s", res.status, res.body)
		}
	}
	c.mustLogin(testPassword) // gives the client its attempts back
	for range 5 {
		if res := c.login("wrong"); res.status != 401 {
			t.Fatalf("got %d %s", res.status, res.body)
		}
	}
	// Now even the right password has to wait, or guessing would go on.
	res := c.login(testPassword)
	if res.status != 429 || res.errorKey() != "too_many_attempts" {
		t.Fatalf("got %d %s", res.status, res.body)
	}
	if after, err := strconv.Atoi(res.header.Get("Retry-After")); err != nil || after < 1 || after > 10 {
		t.Errorf("Retry-After is %q", res.header.Get("Retry-After"))
	}
	c.expect(200, "", "GET", "/api/info", "") // the limit does not touch sessions
}

func TestLoginWithoutPassword(t *testing.T) {
	o := options(t)
	o.Password = auth.Hash{}
	c := newClient(t, serve(t, o))
	c.expect(403, "no_password", "POST", "/api/auth", `{"password":""}`)
	c.expect(403, "no_password", "POST", "/api/auth", `{"password":"anything"}`)
}

func TestNewLoginEndsOldSession(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	old := c.login(testPassword).header.Get("Set-Cookie")
	old, _, _ = strings.Cut(old, ";")
	c.mustLogin(testPassword)
	c.expect(200, "", "GET", "/api/info", "")

	c.http.Jar = nil
	c.expect(401, "unauthorized", "GET", "/api/info", "", "Cookie", old)
}

func TestCSRF(t *testing.T) {
	named := &fakeNamed{}
	o := options(t)
	o.Named = named
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	for _, token := range []string{"", "wrong", c.csrf + "x"} {
		c.expect(403, "csrf", "POST", "/api/bind/reload", "", "X-CSRF-Token", token)
		c.expect(403, "csrf", "DELETE", "/api/auth", "", "X-CSRF-Token", token)
	}
	if named.calls != nil {
		t.Errorf("named got %q without a CSRF token", named.calls)
	}
	c.expect(200, "", "GET", "/api/info", "", "X-CSRF-Token", "") // reading needs none
	c.expect(204, "", "POST", "/api/bind/reload", "")

	// The token of one session is no good for another.
	other := newClient(t, serve(t, o))
	other.mustLogin(testPassword)
	other.expect(403, "csrf", "POST", "/api/bind/reload", "", "X-CSRF-Token", c.csrf)
}

func TestSetPassword(t *testing.T) {
	var saved []auth.Hash
	o := options(t)
	o.SavePassword = func(_ context.Context, _ auth.Role, h auth.Hash) error {
		saved = append(saved, h)
		return nil
	}
	srv := serve(t, o)
	c, cli := newClient(t, srv), newClient(t, srv)
	c.mustLogin(testPassword)
	const body = `{"password":"battery staple"}`
	token := []string{"Authorization", "Bearer " + testToken}

	cli.expect(400, "password_too_short", "PUT", "/api/auth/password", `{"password":"1234567"}`, token...)
	cli.expect(400, "password_too_short", "PUT", "/api/auth/password", `{"password":"ééééééé"}`, token...) // 14 bytes, but 7 characters
	cli.expect(400, "password_too_short", "PUT", "/api/auth/password", `{}`, token...)
	if saved != nil {
		t.Fatal("a refused password was saved")
	}
	c.expect(200, "", "GET", "/api/info", "")

	cli.expect(204, "", "PUT", "/api/auth/password", body, token...)
	if len(saved) != 1 || !saved[0].Matches("battery staple") {
		t.Errorf("saved %v", saved)
	}
	c.expect(401, "unauthorized", "GET", "/api/info", "") // all sessions have ended
	if res := c.login(testPassword); res.status != 401 {
		t.Errorf("the old password: got %d %s", res.status, res.body)
	}
	c.mustLogin("battery staple")
}

// A browser session needs the current password, too.
func TestSetPasswordInSession(t *testing.T) {
	var saved []auth.Hash
	o := options(t)
	o.SavePassword = func(_ context.Context, _ auth.Role, h auth.Hash) error {
		saved = append(saved, h)
		return nil
	}
	srv := serve(t, o)
	c, other := newClient(t, srv), newClient(t, srv)
	c.mustLogin(testPassword)
	other.mustLogin(testPassword)
	const path, body = "/api/auth/password", `{"password":"battery staple","current_password":"correct horse"}`

	for _, wrong := range []string{
		`{"password":"battery staple"}`,
		`{"password":"battery staple","current_password":""}`,
		`{"password":"battery staple","current_password":"battery staple"}`,
		`{"password":"correct horse","current_password":"correct hors"}`,
	} {
		c.expect(403, "wrong_password", "PUT", path, wrong)
	}
	c.expect(400, "password_too_short", "PUT", path, `{"password":"1234567","current_password":"correct horse"}`)
	c.expect(403, "csrf", "PUT", path, body, "X-CSRF-Token", "")
	newClient(t, srv).expect(401, "unauthorized", "PUT", path, body)
	if saved != nil {
		t.Fatal("a refused password was saved")
	}

	c.expect(204, "", "PUT", path, body)
	if len(saved) != 1 || !saved[0].Matches("battery staple") {
		t.Errorf("saved %v", saved)
	}
	for _, old := range []*client{c, other} { // all sessions have ended
		old.expect(401, "unauthorized", "GET", "/api/info", "")
	}
	if res := c.login(testPassword); res.status != 401 {
		t.Errorf("the old password: got %d %s", res.status, res.body)
	}
	c.mustLogin("battery staple")
}

// A stolen session must not be a way around the limit for logins.
func TestSetPasswordLimit(t *testing.T) {
	o := options(t)
	o.SavePassword = func(context.Context, auth.Role, auth.Hash) error {
		t.Error("a password was saved")
		return nil
	}
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	const path = "/api/auth/password"
	for range 5 {
		c.expect(403, "wrong_password", "PUT", path, `{"password":"battery staple","current_password":"wrong"}`)
	}
	res := c.expect(429, "too_many_attempts", "PUT", path, `{"password":"battery staple","current_password":"correct horse"}`)
	if after, err := strconv.Atoi(res.header.Get("Retry-After")); err != nil || after < 1 || after > 10 {
		t.Errorf("Retry-After is %q", res.header.Get("Retry-After"))
	}
	if res := newClient(t, &httptest.Server{URL: c.url}).login(testPassword); res.status != 429 {
		t.Errorf("a login from the same address: got %d %s", res.status, res.body)
	}
	c.expect(200, "", "GET", "/api/info", "") // only guessing is limited
}

// The right password gives a client its attempts back, as after a login.
func TestSetPasswordForgetsAttempts(t *testing.T) {
	o := options(t)
	c := newClient(t, serve(t, o))
	for range 2 {
		c.mustLogin(testPassword)
		for range 4 {
			c.expect(403, "wrong_password", "PUT", "/api/auth/password", `{"password":"correct horse","current_password":"wrong"}`)
		}
		c.expect(204, "", "PUT", "/api/auth/password", `{"password":"correct horse","current_password":"correct horse"}`)
	}
}

func TestSetPasswordNotSaved(t *testing.T) {
	o := options(t)
	o.SavePassword = func(context.Context, auth.Role, auth.Hash) error { return errors.New("read-only file system") }
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	res := c.expect(500, "not_saved", "PUT", "/api/auth/password", `{"password":"battery staple"}`,
		"Authorization", "Bearer "+testToken)
	if !strings.Contains(res.body, "read-only file system") {
		t.Errorf("the answer does not give the reason: %s", res.body)
	}
	// Nothing must change, or the next restart would bring the old password back.
	c.expect(200, "", "GET", "/api/info", "")
	if res := c.login("battery staple"); res.status != 401 {
		t.Errorf("the password that was not saved: got %d %s", res.status, res.body)
	}
	c.mustLogin(testPassword)
}

// A login that arrives while the password changes must not get in with the
// old one.
func TestLoginDuringPasswordChange(t *testing.T) {
	saving, proceed := make(chan struct{}), make(chan struct{})
	o := options(t)
	o.SavePassword = func(context.Context, auth.Role, auth.Hash) error {
		close(saving)
		<-proceed
		return nil
	}
	srv := serve(t, o)
	changed, loggedIn := make(chan int), make(chan int)
	go func() {
		changed <- newClient(t, srv).send("PUT", "/api/auth/password", `{"password":"battery staple"}`,
			"Authorization", "Bearer "+testToken).status
	}()
	<-saving
	go func() { loggedIn <- newClient(t, srv).login(testPassword).status }()
	select {
	case status := <-loggedIn:
		t.Errorf("the login did not wait for the change: got %d", status)
		loggedIn = nil
	case <-time.After(200 * time.Millisecond):
	}
	close(proceed)
	if status := <-changed; status != 204 {
		t.Errorf("the change: got %d", status)
	}
	if loggedIn == nil {
		return
	}
	if status := <-loggedIn; status != 401 {
		t.Errorf("the login with the old password: got %d", status)
	}
}

// Only so many logins wait for their password check, so that many addresses cannot keep all
// others waiting. Where the admin has logged in from before is not held back.
func TestLoginWhenTooManyWait(t *testing.T) {
	o := options(t)
	o.Proxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	o.ViewerPassword = auth.NewHash("only looking")
	s := newServer(o)
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	login := func(client, password string) response {
		return newClient(t, srv).send("POST", "/api/auth", `{"password":"`+password+`"}`,
			"X-Forwarded-For", client)
	}
	const admin, viewer = "198.51.100.1", "198.51.100.2"
	if res := login(admin, testPassword); res.status != 200 {
		t.Fatalf("admin: got %d %s", res.status, res.body)
	}
	if res := login(viewer, "only looking"); res.status != 200 {
		t.Fatalf("viewer: got %d %s", res.status, res.body)
	}
	for i := range 32 { // more than may wait
		s.logins.Admit(netip.AddrFrom4([4]byte{10, 0, byte(i), 1}))
	}

	// The viewer password is known to more, so it earns no trust.
	for _, stranger := range []string{"192.0.2.1", viewer} {
		res := login(stranger, testPassword)
		if res.status != 503 || res.errorKey() != "busy" || res.header.Get("Retry-After") == "" {
			t.Errorf("%s: got %d %s %q", stranger, res.status, res.body, res.header)
		}
	}
	if res := login(admin, testPassword); res.status != 200 {
		t.Errorf("from where the admin logged in: got %d %s", res.status, res.body)
	}
}

// A password change ends the session, and whoever made it has to log in again, also when
// their address is new.
func TestPasswordChangeEarnsTrust(t *testing.T) {
	o := options(t)
	o.Proxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	s := newServer(o)
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c := newClient(t, srv)
	c.mustLogin(testPassword)
	const moved = "192.0.2.1"
	c.expect(204, "", "PUT", "/api/auth/password",
		`{"password":"battery staple","current_password":"correct horse"}`, "X-Forwarded-For", moved)
	for i := range 32 {
		s.logins.Admit(netip.AddrFrom4([4]byte{10, 0, byte(i), 1}))
	}
	res := c.send("POST", "/api/auth", `{"password":"battery staple"}`, "X-Forwarded-For", moved)
	if res.status != 200 {
		t.Errorf("got %d %s", res.status, res.body)
	}
}
