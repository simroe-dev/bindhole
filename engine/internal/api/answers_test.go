package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/golden"
	"bindhole/engine/internal/share"
	"bindhole/engine/internal/statedir"
	"bindhole/engine/internal/statschannel"
)

// The answers that the web UI reads are written into web/tests/api-answers.ts, with the types
// that it expects of them. make test-web checks that file against web/src/api, so a change of
// an answer that the UI does not know of fails here or there. The file also has what BIND has
// to do after requests, for the fake API of the tests of the UI.
const answersFile = "../../../web/tests/api-answers.ts"

const answersHeader = `// Answers of the API, written by make web-answers. Do not edit.

import type { Session } from "../src/api/client";
import type {
  Answer,
  Cluster,
  DnsRecord,
  Info,
  NamedConfig,
  QueryLog,
  RecordLock,
  Statistics,
  Zone,
  ZoneDefaults,
  ZoneHistory,
  ZoneItem,
} from "../src/api/types";
`

// fullCluster has all that a cluster can have, so that the types of it are all checked.
type fullCluster struct{ fakeCluster }

func (f *fullCluster) Status() share.Status {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	return share.Status{Cluster: true, ID: "a", Removed: true,
		Members: []share.MemberStatus{{ID: "a", Name: "ns1", URL: "https://ns1:8443", Self: true},
			{ID: "b", Name: "ns2", URL: "https://ns2:8443", LastContact: at, Problem: "no answer"}},
		Waiting:  []string{"example.test"},
		Problems: map[string]string{"other.test": "bindhole cannot share it"},
		Conflicts: []share.Conflict{{ID: "1", Kind: "records", Zone: "example.test", Name: "www",
			Type: "A", Lost: json.RawMessage(`{"data":[["192.0.2.7"]],"ttl":null}`),
			Served: json.RawMessage(`null`), Server: "ns2", Time: at, Usable: true},
			{ID: "2", Kind: "option", Option: "recursion", Lost: json.RawMessage(`true`),
				Served: json.RawMessage(`false`), Server: "ns2", Time: at}},
	}
}

// answers records what the API answers, for answersFile.
type answers struct {
	t    *testing.T
	c    *client
	text strings.Builder
}

// add sends a request that works, and records the answer as name, of the type in TypeScript.
func (a *answers) add(name, of, method, path, body string) {
	a.t.Helper()
	res := a.c.send(method, path, body)
	if res.status >= http.StatusMultipleChoices {
		a.t.Fatalf("%s %s: %d %s", method, path, res.status, res.body)
	}
	a.record(name, of, res.body)
}

func (a *answers) record(name, of, body string) {
	a.t.Helper()
	var indented bytes.Buffer
	if err := json.Indent(&indented, []byte(strings.TrimSpace(body)), "", "  "); err != nil {
		a.t.Fatalf("%s: %v of %q", name, err, body)
	}
	fmt.Fprintf(&a.text, "\nexport const %s: %s = %s;\n", name, of, indented.String())
}

// volatile is what changes from one run to the next, and what takes its place.
var volatile = []struct {
	form *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)"`),
		`"2026-12-01T12:00:00Z"`},
	{regexp.MustCompile(`\d{8}T\d{6}\.\d{6}Z`), "20261201T120000.000000Z"},
	{regexp.MustCompile(`"csrf": *"[^"]*"`), `"csrf": "token"`},
}

func (a *answers) file(dirs map[string]string) string {
	text := a.text.String()
	for dir, name := range dirs {
		text = strings.ReplaceAll(text, dir, name)
	}
	for _, v := range volatile {
		text = v.form.ReplaceAllString(text, v.with)
	}
	return answersHeader + text
}

// fullOptions has an API with something to say about all that the UI asks.
func fullOptions(t *testing.T) Options {
	t.Helper()
	o := options(t)
	o.Cluster = &fullCluster{}
	o.StatisticsPort = statsChannel(t)
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i, n := range []uint64{5, 8} {
		zones := map[string]statschannel.ZoneCounts{"example.test": {Queries: n - 4}}
		o.Traffic.Add(at.Add(time.Duration(i)*statschannel.SampleEvery), statschannel.Snapshot{Queries: n, Zones: zones})
	}
	journal(t, &o, "../bind/testdata/journal.json")
	o.Dig = fakeDig(t, `printf '%s\n' ';; ->>HEADER<<- opcode: QUERY, status: NOERROR, id: 1' \
	';; flags: qr aa; QUERY: 1' ';; ANSWER SECTION:' 'www.example.test. 300 IN A 192.0.2.1' \
	';; AUTHORITY SECTION:' 'example.test. 3600 IN NS ns.example.net.'`)
	write(t, o.Conf.Path, `options {
	listen-on port 53 { 127.0.0.1; 192.0.2.1; };
	listen-on-v6 { none; };
	allow-query { any; };
	allow-transfer { key "xfer"; };
	recursion no;
	allow-recursion { none; };
	version "warn me";
	hostname none;
	server-id hostname;
	rate-limit { responses-per-second 10; log-only yes; };
};
include "`+o.Conf.ZoneConf+`";
`)
	write(t, o.Zones.File("example.test"), testZone+"; warn me\n")
	write(t, o.Zones.File("broken.test"), "@ A 192.0.2.1\n")
	return o
}

func TestAnswersForTheWebUI(t *testing.T) {
	o := fullOptions(t)
	a := &answers{t: t, c: newClient(t, serve(t, o))}
	login := a.c.login(testPassword)
	a.record("login", "{ session: Session }", login.body)
	a.add("session", "{ session: Session }", "GET", "/api/auth/session", "")

	const zone = "/api/zones/example.test"
	a.add("zones", "{ zones: ZoneItem[] }", "GET", "/api/zones", "")
	a.add("zone", "Zone", "GET", zone, "")
	a.add("record", "DnsRecord", "POST", zone+"/records",
		`{"name": "lost", "type": "CNAME", "data": ["nowhere"], "ttl": 60}`)
	a.add("lock", "RecordLock", "POST", zone+"/locks", `{"name": "www", "type": "A", "comment": "x"}`)
	a.add("locks", "{ locks: RecordLock[] }", "GET", zone+"/locks", "")
	a.add("records", "{ records: DnsRecord[] }", "GET", zone+"/records", "")
	a.add("changedRecords", "{ records: DnsRecord[] }", "POST", zone+"/records:batch",
		`{"changes": [{"action": "create", "record": {"name": "new", "type": "A", "data": ["192.0.2.9"]}}]}`)
	a.add("history", "ZoneHistory", "GET", zone+"/history", "")
	a.add("answer", "Answer", "GET", zone+"/answer?name=www&type=A", "")
	a.add("zoneFromFile", "Zone", "POST", "/api/zones",
		`{"name": "gone.test", "file": "@ 1h SOA ns hostmaster 1 4h 1h 2w 1h\n@ NS ns\nns A 192.0.2.1\n"}`)
	a.c.expect(204, "", "DELETE", "/api/zones/gone.test", "")
	a.add("deletedZones", "{ zones: string[] }", "GET", "/api/deleted-zones", "")
	a.add("deletedHistory", "ZoneHistory", "GET", "/api/zones/gone.test/history", "")

	a.add("zoneDefaults", "ZoneDefaults", "PUT", "/api/zone-defaults",
		`{"name_servers": ["ns1.example.net."], "rname": "hostmaster.example.net."}`)
	a.add("namedConfig", "NamedConfig", "GET", "/api/config/named", "")
	a.add("cluster", "Cluster", "GET", "/api/cluster", "")
	a.add("invite", "{ join: string; expires: string }", "POST", "/api/cluster/invite", "{}")
	a.add("queryLog", "QueryLog", "GET", "/api/querylog", "")
	a.add("statisticsOff", "Statistics", "GET", "/api/statistics", "")
	a.c.expect(204, "", "PUT", "/api/statistics", `{"enabled": true}`)
	a.add("statistics", "Statistics", "GET", "/api/statistics", "")
	a.add("info", "Info", "GET", "/api/info", "")
	o.Named.(*fakeNamed).err = fmt.Errorf("rndc: connect failed")
	a.add("infoUnreachable", "Info", "GET", "/api/info", "")
	o.Named.(*fakeNamed).err = nil
	refused := a.c.expect(404, "zone_not_found", "GET", "/api/zones/no.test", "")
	a.record("refusal", "{ error: { key: string; message: string } }", refused.body)

	a.addPending(o)
	golden.Check(t, answersFile, a.file(map[string]string{o.Zones.Dir: "/var/lib/bind",
		filepath.Dir(o.Conf.Path): "/etc/bind", o.Conf.StateDir.Path: "/var/lib/bindhole"}))
}

// pendingRequests are changes, and other requests after which BIND has to do nothing new. $n
// is replaced by a number, so that each change changes something.
var pendingRequests = []struct{ method, path, body, first string }{
	{"POST", "/zones", `{"name": "z$n.test", "records": [{"name": "@", "type": "NS", "data": ["ns."]}]}`, ""},
	{"DELETE", "/zones/d$n.test", "", "d$n.test"},
	{"POST", "/zones/example.test/records", `{"name": "p$n", "type": "A", "data": ["192.0.2.1"]}`, ""},
	{"PUT", "/zones/example.test", `{"default_ttl": 6$n}`, ""},
	{"POST", "/zones/example.test/locks", `{"name": "l$n", "type": "A"}`, ""},
	{"PUT", "/zone-defaults", `{"refresh": 9$n}`, ""},
	{"PUT", "/config/named", `{"options": {"rate-limit": {"responses_per_second": 1$n}}}`, ""},
	{"PUT", "/statistics", `{"enabled": true}`, ""},
	{"PUT", "/querylog", `{"enabled": true}`, ""},
	{"POST", "/cluster/invite", "{}", ""},
	{"DELETE", "/cluster/members/b", "", ""},
	{"DELETE", "/cluster/conflicts/1", "", ""},
	{"POST", "/bind/reload", "", ""},
	{"POST", "/bind/reconfig", "", ""},
	{"POST", "/bind/restart", "", ""},
}

// addPending records what BIND has to do after each of pendingRequests, with each state
// before it.
func (a *answers) addPending(o Options) {
	a.t.Helper()
	a.text.WriteString("\nexport const pendingChanges: {\n  request: string;\n" +
		"  before: Info[\"pending\"];\n  after: Info[\"pending\"];\n}[] = [\n")
	n := 0
	for _, r := range pendingRequests {
		for _, before := range []statedir.Need{statedir.NeedsNothing, statedir.NeedsReload, statedir.NeedsReconfig} {
			n++
			number := func(s string) string { return strings.ReplaceAll(s, "$n", strconv.Itoa(n)) }
			if r.first != "" {
				a.c.expect(201, "", "POST", "/api/zones",
					`{"name": "`+number(r.first)+`", "records": [{"name": "@", "type": "NS", "data": ["ns."]}]}`)
			}
			setPending(a.t, o.Pending, before)
			res := a.c.send(r.method, "/api"+number(r.path), number(r.body))
			if res.status >= http.StatusMultipleChoices {
				a.t.Fatalf("%s %s: %d %s", r.method, number(r.path), res.status, res.body)
			}
			// The fake API of the tests of the UI gets paths like this, without numbers.
			path := strings.ReplaceAll(r.path, "$n", "1")
			fmt.Fprintf(&a.text, "  { request: %q, before: %q, after: %q },\n",
				r.method+" "+path, before, o.Pending.Get(time.Time{}))
		}
	}
	a.text.WriteString("];\n")
}

// setPending makes need what BIND still has to do.
func setPending(t *testing.T, pending *statedir.Pending, need statedir.Need) {
	t.Helper()
	err := pending.Done(statedir.NeedsReload, time.Now())
	if err == nil && need != statedir.NeedsNothing {
		err = pending.Add(need)
	}
	if err != nil {
		t.Fatal(err)
	}
}
