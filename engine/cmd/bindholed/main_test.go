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
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/socket"
	"bindhole/engine/internal/worker"
)

// writeConfig makes a config for a test, with stand-ins for the programs of BIND. Run as
// root, bindholed runs them as "nobody", so they and what they read are open to it.
func writeConfig(t *testing.T, listen string) string {
	t.Helper()
	dir := t.TempDir()
	// t.TempDir is in a directory that only this user may enter.
	if err := errors.Join(os.Chmod(filepath.Dir(dir), 0o755), os.Chmod(dir, 0o755)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bindhole.conf")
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
user = "nobody"
named_conf = %q
zone_conf = %q
zone_dir = %q
serial = "increment"
`, listen, filepath.Join(dir, "state"), filepath.Join(dir, "token"),
		standIn(t, dir, "fake-checkzone.sh"), standIn(t, dir, "fake-checkconf.sh"),
		namedConf, zoneConf, filepath.Join(dir, "zones"))
	writeAs(t, path, text, 0o600)
	writeAs(t, namedConf, "include \""+zoneConf+"\";\noptions { recursion no; };\n", 0o644)
	return path
}

// standIn copies a stand-in for a program of BIND to dir.
func standIn(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../../internal/bind/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	writeAs(t, path, string(data), 0o755)
	return path
}

// writeAs writes a file with a mode that does not depend on the umask.
func writeAs(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := errors.Join(os.WriteFile(path, []byte(text), mode), os.Chmod(path, mode)); err != nil {
		t.Fatal(err)
	}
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
	req.Close = true // a process that has stopped leaves its connections behind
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

// testSockets are in a directory of the test, for the user who runs it.
func testSockets(t *testing.T) sockets {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	group, err := user.LookupGroupId(me.Gid)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return sockets{
		helper: filepath.Join(dir, "helper.sock"), ports: filepath.Join(dir, "ports.sock"),
		worker: filepath.Join(dir, "worker.sock"), webUser: me.Username,
		reader: filepath.Join(dir, "bindhole.sock"), readerGroup: group.Name,
	}
}

// start runs one of the processes of bindholed, and returns once it has told systemd that it
// is ready. It runs until stop, or else until the test ends.
func start(t *testing.T, run func(context.Context) error) (stop func()) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "notify")
	systemd, err := net.ListenPacket("unixgram", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { systemd.Close() })
	t.Setenv("NOTIFY_SOCKET", socket)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("after the stop: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("the server does not stop")
		}
	})
	t.Cleanup(stop)
	message := make([]byte, 100)
	systemd.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, _, err := systemd.ReadFrom(message); err != nil || string(message[:n]) != "READY=1" {
		t.Fatalf("the message for systemd is %q, %v", message[:n], err)
	}
	return stop
}

func startHelper(t *testing.T, path string, at sockets) (stop func()) {
	t.Helper()
	return start(t, func(ctx context.Context) error { return runHelper(ctx, path, at) })
}

// startWorker also starts the helper, without which no worker runs.
func startWorker(t *testing.T, path string, at sockets) (stop func()) {
	t.Helper()
	stopHelper := startHelper(t, path, at)
	stopWorker := start(t, func(ctx context.Context) error { return runWorker(ctx, path, at) })
	return func() {
		stopWorker()
		stopHelper()
	}
}

func startWeb(t *testing.T, at sockets) (stop func()) {
	t.Helper()
	return start(t, func(ctx context.Context) error { return runWeb(ctx, at) })
}

// readToken reads the token that the helper has made next to the config file.
func readToken(t *testing.T, configPath string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "token"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// A new install has no password: the token sets one, and both survive a
// restart.
func TestFirstStartAndRestart(t *testing.T) {
	address, at := freeAddress(t), testSockets(t)
	path := writeConfig(t, address)
	url := "http://" + address
	const body = `{"password":"battery staple"}`

	stopWorker := startWorker(t, path, at)
	stopWebUI := startWeb(t, at)
	token := readToken(t, path)
	if status, text := request(t, "POST", url+"/api/auth", "", body); status != 403 {
		t.Errorf("login without a password set: got %d %s", status, text)
	}
	if status, text := request(t, "PUT", url+"/api/auth/password", token, body); status != 204 {
		t.Fatalf("setting the password: got %d %s", status, text)
	}
	// The process of the web UI may start again while the worker goes on.
	stopWebUI()
	stopWebUI = startWeb(t, at)
	if status, text := request(t, "POST", url+"/api/auth", "", body); status != 200 {
		t.Errorf("login after the web UI started again: got %d %s", status, text)
	}
	stopWebUI()
	stopWorker()

	startWorker(t, path, at)
	startWeb(t, at)
	if status, text := request(t, "POST", url+"/api/auth", "", body); status != 200 {
		t.Errorf("login after the restart: got %d %s", status, text)
	}
	status, text := request(t, "GET", url+"/api/info", token, "")
	if status != 200 || !strings.Contains(text, `"version":"dev"`) || !strings.Contains(text, "/nonexistent/rndc") {
		t.Errorf("info: got %d %s", status, text)
	}
}

// What the web process passes on, the worker does with the paths and programs of the
// config file.
func TestWorkerChangesBind(t *testing.T) {
	address, at := freeAddress(t), testSockets(t)
	path := writeConfig(t, address)
	startWorker(t, path, at)
	startWeb(t, at)
	url, token := "http://"+address, readToken(t, path)

	dir := filepath.Dir(path)
	if status, text := request(t, "POST", url+"/api/zones", token,
		`{"name": "example.test", "records": [{"name": "@", "type": "NS", "data": ["ns.example.net."]}]}`); status != 201 {
		t.Fatalf("creating a zone: got %d %s", status, text)
	}
	first := files(t, filepath.Join(dir, "zones", "example.test.zone"))
	if status, text := request(t, "POST", url+"/api/zones/example.test/records", token,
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

	status, text := request(t, "PUT", url+"/api/config/named", token, `{"options": {"recursion": true}}`)
	if status != 200 {
		t.Errorf("changing an option: got %d %s", status, text)
	}
	if got := files(t, filepath.Join(dir, "named.conf")); !strings.Contains(got, "recursion yes;") {
		t.Errorf("named.conf is\n%s", got)
	}
	status, text = request(t, "POST", url+"/api/bind/reconfig", token, "")
	if status != 502 || !strings.Contains(text, "/nonexistent/rndc") {
		t.Errorf("reconfig: got %d %s", status, text)
	}
	if status, text := request(t, "POST", url+"/api/bind/restart", token, ""); status != 502 {
		t.Errorf("restart: got %d %s", status, text) // there is no such unit, and maybe no systemctl
	}

	// Outside /api/ is the web UI, which may not be built: check only its
	// header.
	res, err := http.Get(url + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("Content-Security-Policy") == "" {
		t.Error("the web UI does not answer at /")
	}
}

// Whoever takes over the web process still needs a login for everything else, and gets
// nothing to log in with.
func TestWorkerTrustsNoRequest(t *testing.T) {
	at, path := testSockets(t), writeConfig(t, freeAddress(t))
	hash := auth.NewHash("correct horse")
	if err := config.SavePasswordHash(path, auth.Admin, hash); err != nil {
		t.Fatal(err)
	}
	startWorker(t, path, at)
	token := readToken(t, path)
	transport := worker.NewClient(at.worker).Transport()
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/settings", "", 404},
		{"GET", "/api/zones", "", 401},
		{"POST", "/api/bind/reload", "", 401},
		{"PUT", "/api/auth/password", `{"password":"battery staple"}`, 401},
		{"PUT", "/password", `{"hash":"` + hash.String() + `"}`, 404},
	} {
		req, err := http.NewRequest(tc.method, "http://worker"+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := io.ReadAll(res.Body)
		if err := errors.Join(err, res.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != tc.status {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, res.StatusCode, tc.status)
		}
		for _, secret := range []string{token, "argon2id"} {
			if strings.Contains(string(answer), secret) {
				t.Errorf("%s %s answers with a secret", tc.method, tc.path)
			}
		}
	}
}

func TestWithoutWorker(t *testing.T) {
	address, at := freeAddress(t), testSockets(t)
	path := writeConfig(t, address)
	if err := runWeb(t.Context(), at); err == nil || !strings.Contains(err.Error(), "helper") {
		t.Errorf("starting without the helper: got %v", err)
	}
	stopWorker := startWorker(t, path, at)
	startWeb(t, at)
	stopWorker()
	status, text := request(t, "GET", "http://"+address+"/api/info", readToken(t, path), "")
	if status != 502 || !strings.Contains(text, `"no_worker"`) {
		t.Errorf("once the worker is gone: got %d %s", status, text)
	}
}

func TestRun(t *testing.T) {
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	path, at := writeConfig(t, address), testSockets(t)
	// The installer creates the included file before anything else.
	zoneConf := filepath.Join(filepath.Dir(path), "zones.conf")
	writeAs(t, zoneConf, "", 0o644)
	startWorker(t, path, at)
	// Closed before the API answers.
	named := filepath.Join(filepath.Dir(path), "named.conf")
	if data, err := os.ReadFile(named); err != nil || !strings.Contains(string(data), "version none;") {
		t.Errorf("%v, named.conf is\n%s", err, data)
	}
	if err := runWeb(t.Context(), at); err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Errorf("with a busy port: got %v", err)
	}
	free.Close()

	// From the message to systemd on, the port has to be open.
	startWeb(t, at)
	if status, text := request(t, "GET", "http://"+address+"/api/auth/session", "", ""); status != 200 {
		t.Errorf("got %d %s", status, text)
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
	used, err := findPrograms(cfg)
	if err != nil {
		t.Fatal(err)
	}
	applyDefaults(t.Context(), used.namedConf(cfg), used.rndc)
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
	at := testSockets(t)
	path := writeConfig(t, freeAddress(t))
	check := func(what string, err error) {
		t.Helper()
		failed, ok := errors.AsType[*net.OpError](err)
		if !ok || failed.Net != "unixgram" || !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: got %v", what, err)
		}
	}
	missing := filepath.Join(t.TempDir(), "missing")
	t.Setenv("NOTIFY_SOCKET", missing)
	check("the helper", runHelper(t.Context(), path, at))

	startHelper(t, path, at)
	t.Setenv("NOTIFY_SOCKET", missing)
	check("the worker", runWorker(t.Context(), path, at))
	check("the web UI", runWeb(t.Context(), at))
}

func TestRunWithoutConfig(t *testing.T) {
	if err := runWorker(t.Context(), "/nonexistent/bindhole.conf", testSockets(t)); err == nil {
		t.Error("no error")
	}
}

func TestSocketWithoutUser(t *testing.T) {
	at := testSockets(t)
	if l, err := socket.ListenFor(at.worker, "no-such-user"); err == nil {
		l.Close()
		t.Error("there is a socket without its user")
	}
}

// Two flags that each want something else must not leave it to chance which one wins.
func TestFlags(t *testing.T) {
	for _, tc := range []struct{ args, flag string }{ // no flag: refused
		{"", "none"},
		{"--worker", "worker"},
		{"--helper --config /x", "helper"},
		{"--enable-tls --system-ports", webFlags},
		{"--get listen", "get"},
		{"--worker --version", "worker"}, // how the units find an older bindhole
		{"--worker --helper", ""},
		{"--get listen --check-delete", ""},
		{"--enable-tls --remove-include", ""},
		{"--ask info --get listen", ""},
		{"nonsense", ""},
	} {
		var messages strings.Builder
		c, err := parseFlags(strings.Fields(tc.args), &messages)
		if tc.flag == "" {
			if err == nil || messages.Len() == 0 {
				t.Errorf("%s: got %v and the message %q", tc.args, err, messages.String())
			}
			continue
		}
		if err != nil || strings.TrimPrefix(tc.flag, "none") != c.flag {
			t.Errorf("%s: got %v, %+v", tc.args, err, c)
		}
	}
}

// Root's commands go to the worker without a port.
func TestCallAPI(t *testing.T) {
	path, at := writeConfig(t, freeAddress(t)), testSockets(t)
	startWorker(t, path, at)
	call := func(call, body, want string) {
		t.Helper()
		var out strings.Builder
		err := callAPI(at.worker, call, strings.NewReader(body)).do(t.Context(), path, &out)
		if err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("%s: got %q, %v", call, out.String(), err)
		}
	}
	call("GET zones", "", "\n200")
	call("PUT auth/password", `{"password":"battery staple"}`, "\n204")
	call("DELETE zones/missing.test", "", "\n404")
	if err := callAPI(at.worker, "zones", nil).do(t.Context(), path, io.Discard); err == nil {
		t.Error("no error without a method")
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
