package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/config"
)

func writeConfig(t *testing.T, listen string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "bindhole.conf")
	testdata, err := filepath.Abs("../../internal/bind/testdata")
	if err != nil {
		t.Fatal(err)
	}
	namedConf, zoneConf := filepath.Join(dir, "named.conf"), filepath.Join(dir, "zones.conf")
	text := fmt.Sprintf(`
listen = %q
state_dir = %q

[auth]
token_file = %q

[bind]
rndc = "/nonexistent/rndc"
checkzone = %q
checkconf = %q
service = "not-a-unit-of-bindhole"
named_conf = %q
zone_conf = %q
zone_dir = %q
serial = "increment"
`, listen, filepath.Join(dir, "state"), filepath.Join(dir, "token"), filepath.Join(testdata, "fake-checkzone.sh"),
		filepath.Join(testdata, "fake-checkconf.sh"), namedConf, zoneConf, filepath.Join(dir, "zones"))
	for name, text := range map[string]string{
		path:      text,
		namedConf: "include \"" + zoneConf + "\";\noptions { recursion no; };\n",
	} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// files takes a pattern, as the names of backups carry the time.
func files(t *testing.T, pattern string) string {
	t.Helper()
	paths, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	var all string
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		all += string(data)
	}
	return all
}

func request(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

// A new install has no password: the token sets one, and both survive a
// restart.
func TestFirstStartAndRestart(t *testing.T) {
	path := writeConfig(t, "127.0.0.1:8087")
	start := func() *httptest.Server {
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		handler, _, err := newHandler(cfg, path, &bind.Traffic{})
		if err != nil {
			t.Fatal(err)
		}
		return httptest.NewServer(handler)
	}
	const body = `{"password":"battery staple"}`

	srv := start()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "token"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(data))
	if status, text := request(t, "POST", srv.URL+"/api/auth", "", body); status != 403 {
		t.Errorf("login without a password set: got %d %s", status, text)
	}
	if status, text := request(t, "PUT", srv.URL+"/api/auth/password", token, body); status != 204 {
		t.Fatalf("setting the password: got %d %s", status, text)
	}
	srv.Close()

	srv = start()
	defer srv.Close()
	if status, text := request(t, "POST", srv.URL+"/api/auth", "", body); status != 200 {
		t.Errorf("login after the restart: got %d %s", status, text)
	}
	status, text := request(t, "GET", srv.URL+"/api/info", token, "")
	if status != 200 || !strings.Contains(text, `"version":"dev"`) || !strings.Contains(text, "/nonexistent/rndc") {
		t.Errorf("info: got %d %s", status, text)
	}

	// The API must use the paths and programs of the config file.
	dir := filepath.Dir(path)
	if status, text := request(t, "POST", srv.URL+"/api/zones", token,
		`{"name": "example.test", "records": [{"name": "@", "type": "NS", "data": ["ns.example.net."]}]}`); status != 201 {
		t.Fatalf("creating a zone: got %d %s", status, text)
	}
	first := files(t, filepath.Join(dir, "zones", "example.test.zone"))
	if status, text := request(t, "POST", srv.URL+"/api/zones/example.test/records", token,
		`{"name": "www", "type": "A", "data": ["192.0.2.1"]}`); status != 201 {
		t.Errorf("adding a record: got %d %s", status, text)
	}
	if got := files(t, filepath.Join(dir, "zones", "example.test.zone")); !strings.Contains(got, "www\tIN\tA\t192.0.2.1\n") ||
		!strings.Contains(got, "\t2          ; serial\n") {
		t.Errorf("the zone file is\n%s", got)
	}
	if got := files(t, filepath.Join(dir, "state", "backups", "example.test-*")); got != first || first == "" {
		t.Errorf("the backup is\n%s\nwant\n%s", got, first)
	}
	if got := files(t, filepath.Join(dir, "zones.conf")); !strings.Contains(got, "file \""+dir+"/zones/example.test.zone\";") {
		t.Errorf("the zone statements are\n%s", got)
	}

	if status, text := request(t, "PUT", srv.URL+"/api/config/named", token, `{"options": {"recursion": true}}`); status != 200 {
		t.Errorf("changing an option: got %d %s", status, text)
	}
	if got := files(t, filepath.Join(dir, "named.conf")); !strings.Contains(got, "recursion yes;") {
		t.Errorf("named.conf is\n%s", got)
	}
	if status, text := request(t, "POST", srv.URL+"/api/bind/reconfig", token, ""); status != 502 || !strings.Contains(text, "/nonexistent/rndc") {
		t.Errorf("reconfig: got %d %s", status, text)
	}
	if status, text := request(t, "POST", srv.URL+"/api/bind/restart", token, ""); status != 502 {
		t.Errorf("restart: got %d %s", status, text) // there is no such unit, and maybe no systemctl
	}

	// Outside /api/ is the web UI, which may not be built: check only its
	// header.
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("Content-Security-Policy") == "" {
		t.Error("the web UI does not answer at /")
	}
}

func TestRun(t *testing.T) {
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	path := writeConfig(t, address)
	if err := run(t.Context(), path); !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("with a busy port: got %v", err)
	}
	free.Close()

	socket := filepath.Join(t.TempDir(), "notify")
	systemd, err := net.ListenPacket("unixgram", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer systemd.Close()
	t.Setenv("NOTIFY_SOCKET", socket)
	// The installer creates the included file before anything else.
	zoneConf := filepath.Join(filepath.Dir(path), "zones.conf")
	if err := os.WriteFile(zoneConf, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx, path) }()
	// From this message on, the port has to be open.
	message := make([]byte, 100)
	systemd.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, _, err := systemd.ReadFrom(message); err != nil || string(message[:n]) != "READY=1" {
		t.Fatalf("the message for systemd is %q, %v", message[:n], err)
	}
	// Closed before the API answers.
	named := filepath.Join(filepath.Dir(path), "named.conf")
	if data, err := os.ReadFile(named); err != nil || !strings.Contains(string(data), "version none;") {
		t.Errorf("%v, named.conf is\n%s", err, data)
	}
	if status, text := request(t, "GET", "http://"+address+"/api/auth/session", "", ""); status != 200 {
		t.Errorf("got %d %s", status, text)
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("after the stop: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Error("the server does not stop")
	}
}

// The installer and the bindhole command use these.
func TestJobs(t *testing.T) {
	path := writeConfig(t, "127.0.0.1:8087")
	dir := filepath.Dir(path)
	namedConf, zoneConf := filepath.Join(dir, "named.conf"), filepath.Join(dir, "zones.conf")
	do := func(what string, j job, want string) {
		t.Helper()
		var out strings.Builder
		if err := j.do(t.Context(), path, &out); err != nil || out.String() != want {
			t.Errorf("%s: got %q, %v, want %q", what, out.String(), err, want)
		}
	}
	do("get", getSetting("listen"), "127.0.0.1:8087\n")
	do("add", addInclude(namedConf), namedConf+" already includes "+zoneConf+"\n")
	do("remove", removeInclude, namedConf+" no longer includes "+zoneConf+"\n")
	do("remove again", removeInclude, namedConf+" does not include "+zoneConf+"\n")
	do("add again", addInclude(namedConf), namedConf+" now includes "+zoneConf+"\n")
	if got, want := files(t, namedConf), "options { recursion no; };\ninclude \""+zoneConf+"\";\n"; got != want {
		t.Errorf("named.conf is\n%s\nwant\n%s", got, want)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	applyDefaults(t.Context(), cfg)
	do("remove defaults", removeDefaults,
		namedConf+": allow-transfer removed; version removed; hostname removed\n")
	do("remove defaults again", removeDefaults, "")

	for what, j := range map[string]job{
		"a key that does not exist":  getSetting("zones"),
		"a file that does not exist": addInclude(filepath.Join(dir, "missing")),
	} {
		var out strings.Builder
		if err := os.WriteFile(namedConf, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := j.do(t.Context(), path, &out); err == nil || out.String() != "" {
			t.Errorf("%s: got %q, %v", what, out.String(), err)
		}
	}
	if err := getSetting("listen").do(t.Context(), "/nonexistent/bindhole.conf", io.Discard); err == nil {
		t.Error("no error without a config file")
	}
}

// systemd waits for the message, so bindholed must not go on without it.
func TestRunWithoutNotify(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", filepath.Join(t.TempDir(), "missing"))
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free.Close()
	err = run(t.Context(), writeConfig(t, free.Addr().String()))
	failed, ok := errors.AsType[*net.OpError](err)
	if !ok || failed.Net != "unixgram" || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestRunWithoutConfig(t *testing.T) {
	if err := run(t.Context(), "/nonexistent/bindhole.conf"); err == nil {
		t.Error("no error")
	}
}

func TestListen(t *testing.T) {
	for address, want := range map[string]string{
		"0.0.0.0:0":   "0.0.0.0:", // and not [::], which would include IPv6
		"127.0.0.1:0": "127.0.0.1:",
	} {
		l, err := listen(address)
		if err != nil {
			t.Error(err)
			continue
		}
		if got := l.Addr().String(); !strings.HasPrefix(got, want) {
			t.Errorf("%s listens on %s, want %s", address, got, want)
		}
		l.Close()
	}
}

// A stop must not pass for a clean one if it cuts off a request.
func TestShutDownWithRunningRequest(t *testing.T) {
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	defer srv.Close()
	go func() {
		defer close(done)
		if res, err := http.Get(srv.URL); err == nil {
			res.Body.Close()
		}
	}()
	<-entered
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // as after the signal to stop
	err := shutDown(ctx, srv.Config, 10*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	close(release)
	<-done
}
