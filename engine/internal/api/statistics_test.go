package api

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/statschannel"
)

// statsChannel stands in for the statistics channel of named, which has no
// queries for the zone of the tests, and returns its port.
func statsChannel(t *testing.T) uint16 {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := `{"json-stats-version":"1.7","boot-time":"2026-12-22T22:05:36Z",` +
			`"opcodes":{"QUERY":9},"rcodes":{"NOERROR":9},"qtypes":{"A":9}}`
		if r.URL.Path == "/json/v1/zones" {
			answer = `{"json-stats-version":"1.7","views":{"_default":{"zones":[` +
				`{"name":"other.test","rcodes":{"QryNXDOMAIN":1},"qtypes":{"A":9}}]}}}`
		}
		w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return uint16(srv.Listener.Addr().(*net.TCPAddr).Port)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type statisticsBody struct {
	Enabled bool
	Error   string
	Queries *uint64
	Zones   map[string]statschannel.ZoneCounts
	History []statschannel.Point
}

func TestStatisticsSwitch(t *testing.T) {
	o := options(t)
	o.StatisticsPort = statsChannel(t)
	named := o.Named.(*fakeNamed)
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)

	off := get[statisticsBody](c, "/api/statistics")
	if off.Enabled || off.Error != "" || off.Queries != nil || off.History == nil {
		t.Errorf("before: %+v", off)
	}
	c.expect(400, "bad_json", "PUT", "/api/statistics", "{}")

	c.expect(204, "", "PUT", "/api/statistics", `{"enabled":true}`)
	channel := fmt.Sprintf("inet 127.0.0.1 port %d allow", o.StatisticsPort)
	if text := readFile(t, o.Conf.ZoneConf); !strings.Contains(text, channel) ||
		!strings.Contains(text, "zone-statistics yes;") {
		t.Errorf("with statistics:\n%s", text)
	}
	on := get[statisticsBody](c, "/api/statistics")
	if !on.Enabled || on.Error != "" || on.Queries == nil || *on.Queries != 9 {
		t.Errorf("with statistics: %+v", on)
	}
	// named says nothing about a zone without queries, but it is counted.
	if quiet, ok := on.Zones["example.test"]; !ok || quiet.Queries != 0 {
		t.Errorf("zones: %+v", on.Zones)
	}

	c.expect(204, "", "PUT", "/api/statistics", `{"enabled":false}`)
	if text := readFile(t, o.Conf.ZoneConf); strings.Contains(text, "statistics") {
		t.Errorf("without statistics:\n%s", text)
	}
	if want := []string{"reconfig", "reconfig"}; !slices.Equal(named.calls, want) {
		t.Errorf("named was told %q", named.calls)
	}
}

func TestStatisticsHistory(t *testing.T) {
	o := options(t)
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for i, n := range []uint64{5, 8} {
		zones := map[string]statschannel.ZoneCounts{"example.test": {Queries: n - 4}}
		sample := statschannel.Snapshot{Queries: n, Zones: zones}
		o.Traffic.Add(at.Add(time.Duration(i)*statschannel.SampleEvery), sample)
	}
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	for path, want := range map[string]uint64{
		"/api/statistics":                    3,
		"/api/statistics?zone=Example.Test.": 3,
		"/api/statistics?zone=other.test":    0,
	} {
		h := get[statisticsBody](c, path).History
		if len(h) != 1 || h[0].Queries != want {
			t.Errorf("%s: history %+v, want %d", path, h, want)
		}
	}
}

func TestStatisticsNotServed(t *testing.T) {
	o := options(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o.StatisticsPort = uint16(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil { // now nothing listens there
		t.Fatal(err)
	}
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	res := c.expect(502, "command_failed", "PUT", "/api/statistics", `{"enabled":true}`)
	if !strings.Contains(res.body, "does not answer on port") {
		t.Errorf("got %s", res.body)
	}
	s := get[statisticsBody](c, "/api/statistics")
	if !s.Enabled || s.Error == "" || s.Queries != nil {
		t.Errorf("got %+v", s)
	}
}

// journal gives the API a fake journalctl, which answers with stdout, and
// returns the file in which it notes its arguments.
func journal(t *testing.T, o *Options, stdout string) string {
	t.Helper()
	path, err := filepath.Abs("../bind/testdata/fake-journalctl.sh")
	if err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKE_JOURNAL_ARGS", args)
	t.Setenv("FAKE_JOURNAL_STDOUT", stdout)
	o.Journal = querylog.Journal{Path: path, Unit: "named"}
	return args
}

type queryLogBody struct {
	Enabled bool
	Error   string
	Queries []querylog.Query
}

func TestQueryLog(t *testing.T) {
	o := options(t)
	args := journal(t, &o, "../bind/testdata/journal.json")
	named := o.Named.(*fakeNamed)
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)

	got := get[queryLogBody](c, "/api/querylog")
	if got.Enabled || got.Error != "" || len(got.Queries) != 4 {
		t.Errorf("got %+v", got)
	}
	get[queryLogBody](c, "/api/querylog?zone=LAB.test.&limit=5")
	end := "--lines\n5\n--grep\n" + `query: (\S+\.)?lab\.test ` + "\n"
	if a := readFile(t, args); !strings.HasSuffix(a, end) {
		t.Errorf("journalctl ran with %q", a)
	}
	for _, limit := range []string{"0", "1001", "all"} {
		c.expect(400, "invalid_limit", "GET", "/api/querylog?limit="+limit, "")
	}

	for _, value := range []string{"true", "false"} {
		c.expect(204, "", "PUT", "/api/querylog", `{"enabled":`+value+`}`)
		word := map[string]string{"true": "yes", "false": "no"}[value]
		if text := readFile(t, o.Conf.Path); !strings.Contains(text, "querylog "+word+";") {
			t.Errorf("named.conf:\n%s", text)
		}
		if got := get[queryLogBody](c, "/api/querylog"); fmt.Sprint(got.Enabled) != value {
			t.Errorf("enabled is %v after %s", got.Enabled, value)
		}
	}
	if want := []string{"querylog true", "querylog false"}; !slices.Equal(named.calls, want) {
		t.Errorf("named was told %q", named.calls)
	}
}

// A switch that rndc does not take must not take effect at the next start either.
func TestQueryLogNotSwitched(t *testing.T) {
	o := options(t)
	o.Named = &fakeNamed{err: errors.New("rndc: connect failed")}
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	before := readFile(t, o.Conf.Path)
	c.expect(502, "command_failed", "PUT", "/api/querylog", `{"enabled":true}`)
	if after := readFile(t, o.Conf.Path); after != before {
		t.Errorf("named.conf is\n%s\nwas\n%s", after, before)
	}
}

func TestQueryLogUnreadable(t *testing.T) {
	o := options(t)
	journal(t, &o, "/nonexistent")
	t.Setenv("FAKE_JOURNAL_EXIT", "2")
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	res := c.expect(200, "", "GET", "/api/querylog", "")
	if !strings.Contains(res.body, `"queries":[]`) || !strings.Contains(res.body, `"error":"`) {
		t.Errorf("got %s", res.body)
	}
}
