package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/statedir"
	"bindhole/engine/internal/statschannel"
)

const (
	testToken    = "token-of-the-tests"
	testPassword = "correct horse"
	// The hash of testPassword at the lowest cost, to keep the tests fast.
	testHash = "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHRzb21lc2FsdA$bIKRw3Ua1pluirFy81fnppmR01EnUxY3hLEBwbWxBG8"
)

type fakeNamed struct {
	calls        []string
	err          error
	queryLogging bool
}

func (f *fakeNamed) Status(context.Context) (program.Status, error) {
	if f.err != nil {
		return program.Status{}, f.err
	}
	return program.Status{Version: "BIND 9.18.49", Zones: 103, AutomaticZones: 98, LastReload: "done",
		QueryLogging: f.queryLogging}, nil
}

func (f *fakeNamed) Reload(context.Context) error {
	f.calls = append(f.calls, "reload")
	return f.err
}

func (f *fakeNamed) Reconfig(context.Context) error {
	f.calls = append(f.calls, "reconfig")
	return f.err
}

func (f *fakeNamed) Restart(context.Context) error {
	f.calls = append(f.calls, "restart")
	return f.err
}

func (f *fakeNamed) SetQueryLog(_ context.Context, want program.QueryLog) error {
	f.calls = append(f.calls, fmt.Sprint("querylog ", want.Enabled))
	f.queryLogging = want.Enabled
	return f.err
}

// options returns a working setup. Tests change what they are about.
func options(t *testing.T) Options {
	t.Helper()
	var hash auth.Hash
	if err := hash.UnmarshalText([]byte(testHash)); err != nil {
		t.Fatal(err)
	}
	zones := testZones(t)
	return Options{
		Version:        "v1.2.3",
		Named:          &fakeNamed{},
		Conf:           zones.Conf,
		Zones:          zones,
		Traffic:        &statschannel.Traffic{},
		Pending:        &statedir.Pending{},
		Token:          testToken,
		Password:       hash,
		SavePassword:   func(context.Context, auth.Role, auth.Hash) error { return nil },
		SessionTimeout: 30 * time.Minute,
	}
}

func serve(t *testing.T, o Options) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(New(o))
	t.Cleanup(srv.Close)
	return srv
}

// client acts like a browser: it keeps cookies and adds the CSRF token. Headers
// that a test sets win.
type client struct {
	t    *testing.T
	url  string
	http http.Client
	csrf string
}

func newClient(t *testing.T, srv *httptest.Server) *client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, url: srv.URL, http: http.Client{Jar: jar}}
}

type response struct {
	status int
	header http.Header
	body   string
}

func (r response) errorKey() string {
	var body struct {
		Error struct{ Key, Message string }
	}
	if json.Unmarshal([]byte(r.body), &body) != nil || body.Error.Message == "" {
		return "no error: " + r.body
	}
	return body.Error.Key
}

func (c *client) send(method, path, body string, header ...string) response {
	c.t.Helper()
	req, err := http.NewRequest(method, c.url+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	for i := 0; i < len(header); i += 2 {
		if header[i] == "Host" {
			req.Host = header[i+1] // the client ignores it among the headers
		}
		req.Header.Set(header[i], header[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return response{res.StatusCode, res.Header, string(data)}
}

func (c *client) expect(status int, key, method, path, body string, header ...string) response {
	c.t.Helper()
	res := c.send(method, path, body, header...)
	if res.status != status || key != "" && res.errorKey() != key {
		c.t.Errorf("%s %s %s %q: got %d %s, want %d %s", method, path, body, header, res.status, res.body, status, key)
	}
	return res
}

type sessionBody struct {
	Session struct {
		Valid    bool
		CSRF     string
		Validity int
		Role     auth.Role
	}
}

func (c *client) login(password string) response {
	c.t.Helper()
	body, _ := json.Marshal(map[string]string{"password": password})
	res := c.send("POST", "/api/auth", string(body))
	if res.status == 200 {
		c.csrf = c.parseSession(res).Session.CSRF
	}
	return res
}

func (c *client) mustLogin(password string) {
	c.t.Helper()
	if res := c.login(password); res.status != 200 {
		c.t.Fatalf("login: got %d %s", res.status, res.body)
	}
}

func (c *client) parseSession(res response) sessionBody {
	c.t.Helper()
	var body sessionBody
	if err := json.Unmarshal([]byte(res.body), &body); err != nil {
		c.t.Fatalf("%v in %s", err, res.body)
	}
	return body
}

func TestOnlyLoginIsPublic(t *testing.T) {
	s := newServer(options(t))
	srv := httptest.NewServer(s)
	defer srv.Close()
	var public []string
	for _, rt := range s.routes() {
		if rt.access == anyone {
			public = append(public, rt.pattern)
			continue
		}
		method, path, _ := strings.Cut(rt.pattern, " ")
		c := newClient(t, srv)
		res := c.expect(401, "unauthorized", method, path, "")
		if res.header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: no WWW-Authenticate header", rt.pattern)
		}
		c.expect(401, "unauthorized", method, path, "", "Cookie", cookieName+"=AAAAAAAAAAAAAAAAAAAAAAAAAA")
		c.expect(401, "unauthorized", method, path, "", "Cookie", cookieName+"=")
		c.expect(401, "unauthorized", method, path, "", "Authorization", "Bearer wrong")
	}
	// The last two are for other servers of a cluster, whose sealed messages prove who they are.
	want := []string{"POST /api/auth", "GET /api/auth/session",
		"POST /api/cluster/join", "POST /api/cluster/sync"}
	if !slices.Equal(public, want) {
		t.Errorf("routes without a login: %q, want %q", public, want)
	}
	if calls := s.named.(*fakeNamed).calls; calls != nil {
		t.Errorf("named got %q from requests without a login", calls)
	}
}

func TestToken(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	for _, ok := range []string{"Bearer " + testToken, "bearer " + testToken} {
		c.expect(200, "", "GET", "/api/info", "", "Authorization", ok)
		c.expect(204, "", "POST", "/api/bind/reload", "", "Authorization", ok) // needs no CSRF token
	}
	for _, wrong := range []string{
		"Bearer", "Bearer ", "Bearer  " + testToken, "Bearer " + testToken + "x", "Bearer " + testToken[1:],
		testToken, "Basic " + testToken,
	} {
		c.expect(401, "unauthorized", "GET", "/api/info", "", "Authorization", wrong)
	}

	// A reverse proxy may use the Authorization header for itself.
	c.mustLogin(testPassword)
	c.expect(200, "", "GET", "/api/info", "", "Authorization", "Basic dXNlcjpwYXNz")
	// But a wrong API token is an error, even with a good session.
	c.expect(401, "unauthorized", "GET", "/api/info", "", "Authorization", "Bearer wrong")
}

func TestTokenFromThisHost(t *testing.T) {
	const server, other = "192.0.2.1:8080", "192.0.2.7:40000"
	for _, tc := range []struct {
		client, local, token string
		remoteToken          bool
		status               int
	}{
		{"127.0.0.1:40000", "127.0.0.1:8080", testToken, false, 200},
		{"[::1]:40000", "[::1]:8080", testToken, false, 200},
		{"192.0.2.1:40000", server, testToken, false, 200}, // the server's own address
		{other, server, testToken, false, 403},
		{other, server, "wrong", false, 403},
		{other, server, testToken, true, 200},
	} {
		o := options(t)
		o.RemoteToken = tc.remoteToken
		local := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(tc.local))
		ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, local)
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/info", nil)
		r.RemoteAddr = tc.client
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		New(o).ServeHTTP(w, r)
		res := response{w.Code, w.Header(), w.Body.String()}
		if res.status != tc.status || tc.status == 403 && res.errorKey() != "token_not_local" {
			t.Errorf("%+v: got %d %s", tc, res.status, res.body)
		}
	}
}

// The socket answers these two requests, and nothing else.
func TestReader(t *testing.T) {
	reader := NewReader(options(t))
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/info", 200},
		{"GET", "/api/zones", 200},
		{"POST", "/api/zones", 405},
		{"GET", "/api/zones/example.com", 404},
		{"GET", "/api/config/named", 404},
		{"POST", "/api/bind/reload", 404},
		{"PUT", "/api/auth/password", 404},
	} {
		w := httptest.NewRecorder()
		reader.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s %s: got %d %s, want %d", tc.method, tc.path, w.Code, w.Body, tc.status)
		}
	}
}

func TestEmptyTokenMatchesNothing(t *testing.T) {
	o := options(t)
	o.Token = ""
	c := newClient(t, serve(t, o))
	for _, header := range []string{"Bearer", "Bearer "} {
		c.expect(401, "unauthorized", "GET", "/api/info", "", "Authorization", header)
	}
}

func TestUnknownRoutes(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	for _, path := range []string{"/api/", "/api/nothing", "/api/info/", "/api/bind/stop"} {
		res := c.expect(404, "not_found", "GET", path, "")
		if got := res.header.Get("Content-Type"); got != "application/json" {
			t.Errorf("%s: the Content-Type is %s", path, got)
		}
	}
	for _, tc := range []struct{ method, path, allow string }{
		{"GET", "/api/bind/reload", "POST"},
		{"PUT", "/api/auth", "DELETE, POST"},
		{"OPTIONS", "/api/info", "GET, HEAD"}, // so browsers refuse requests of other sites
	} {
		res := c.expect(405, "method_not_allowed", tc.method, tc.path, "")
		if got := res.header.Get("Allow"); got != tc.allow {
			t.Errorf("%s %s: Allow is %q, want %q", tc.method, tc.path, got, tc.allow)
		}
	}
}

func TestHeaders(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	for _, path := range []string{"/api/auth/session", "/api/info", "/api/nothing"} {
		res := c.send("GET", path, "")
		for name, want := range map[string]string{
			"Cache-Control":          "no-store",
			"X-Content-Type-Options": "nosniff",
			"Content-Type":           "application/json",
		} {
			if got := res.header.Get(name); got != want {
				t.Errorf("%s: %s is %q, want %q", path, name, got, want)
			}
		}
	}
}

func TestInfo(t *testing.T) {
	named := &fakeNamed{}
	o := options(t)
	o.Named = named
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)

	status := `{"reachable":true,"version":"BIND 9.18.49","config_file":"","zones":103,"automatic_zones":98,"last_reload":"done","query_logging":false}`
	if res := c.expect(200, "", "GET", "/api/info", ""); res.body != `{"version":"v1.2.3","named":`+status+`,"pending":""}`+"\n" {
		t.Errorf("info is %s", res.body)
	}
	if res := c.expect(200, "", "GET", "/api/bind/status", ""); res.body != status+"\n" {
		t.Errorf("status is %s", res.body)
	}

	// The UI has to work when named does not, so this is not an error.
	named.err = errors.New("rndc: connect failed")
	status = `{"reachable":false,"error":"rndc: connect failed"}`
	if res := c.expect(200, "", "GET", "/api/info", ""); res.body != `{"version":"v1.2.3","named":`+status+`,"pending":""}`+"\n" {
		t.Errorf("info is %s", res.body)
	}
	if res := c.expect(200, "", "GET", "/api/bind/status", ""); res.body != status+"\n" {
		t.Errorf("status is %s", res.body)
	}
}

func TestBindCommands(t *testing.T) {
	named := &fakeNamed{}
	o := options(t)
	o.Named = named
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	var want []string
	for _, command := range []string{"reload", "reconfig", "restart"} {
		c.expect(204, "", "POST", "/api/bind/"+command, "")
		if want = append(want, command); !slices.Equal(named.calls, want) {
			t.Errorf("named got %q, want %q", named.calls, want)
		}
	}

	named.err = errors.New("rndc: 'x' failed: failure")
	message := func(command, want string) {
		t.Helper()
		res := c.expect(502, "command_failed", "POST", "/api/bind/"+command, "")
		if !strings.Contains(res.body, `"message":"rndc: 'x' failed: failure`+want+`"`) {
			t.Errorf("%s: got %s, want %s", command, res.body, want)
		}
	}
	for _, command := range []string{"reload", "reconfig", "restart"} {
		message(command, "")
	}

	// rndc does not say why, but named-checkconf does.
	write(t, o.Conf.Path, "options { reject me; };\n")
	reason := "named would not accept this configuration: " + o.Conf.Path + ":1: unknown option 'reject me'."
	message("reload", ". "+reason)
	message("reconfig", ". "+reason)

	// With such a configuration, there would be no named after a restart.
	for _, err := range []error{nil, named.err} {
		named.calls, named.err = nil, err
		if res := c.expect(422, "config_rejected", "POST", "/api/bind/restart", ""); !strings.Contains(res.body, reason) {
			t.Errorf("restart: got %s", res.body)
		}
		if named.calls != nil {
			t.Errorf("named got %q", named.calls)
		}
	}
}
