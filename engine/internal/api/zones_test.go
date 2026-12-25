package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/statedir"
)

const testZone = `$TTL 1h
@	IN	SOA	ns.example.net. hostmaster 7 4h 1h 2w 1h
	IN	NS	ns.example.net.
www	300	IN	A	192.0.2.1
	300	IN	A	192.0.2.2
	IN	HINFO	"PC" "none"
`

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// testZones has example.test, in named.conf too. The stand-ins for named-check*
// reject "reject me" and warn about "warn me".
func testZones(t *testing.T) *bind.Zones {
	t.Helper()
	testdata, err := filepath.Abs("../bind/testdata")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	state := statedir.Dir{Path: filepath.Join(dir, "state")}
	conf := &namedconf.Conf{
		Path:      filepath.Join(dir, "named.conf"),
		ZoneConf:  filepath.Join(dir, "named.conf.bindhole"),
		StateDir:  state,
		Checkconf: program.Checkconf{Path: filepath.Join(testdata, "fake-checkconf.sh")},
	}
	zones := &bind.Zones{
		Dir:       t.TempDir(),
		StateDir:  state,
		Checkzone: program.Checkzone{Path: filepath.Join(testdata, "fake-checkzone.sh")},
		Conf:      conf,
		Serial:    bind.SerialIncrement,
		Cache:     &bind.Cache{},
	}
	write(t, conf.Path, "options {\n\trecursion no;\n};\ninclude \""+conf.ZoneConf+"\";\n")
	write(t, conf.ZoneConf, "zone \"example.test\" { type primary; file \""+zones.File("example.test")+"\"; };\n")
	write(t, zones.File("example.test"), testZone)
	return zones
}

func zoneClient(t *testing.T) (*client, *bind.Zones) {
	t.Helper()
	o := options(t)
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	return c, o.Zones
}

// get fails the test unless the request works.
func get[T any](c *client, path string) T {
	c.t.Helper()
	var body T
	res := c.expect(200, "", "GET", path, "")
	if err := json.Unmarshal([]byte(res.body), &body); err != nil {
		c.t.Fatalf("%v in %s", err, res.body)
	}
	return body
}

func (c *client) records(query string) []string {
	c.t.Helper()
	var list []string
	for _, r := range get[struct{ Records []bind.Record }](c, "/api/zones/example.test/records"+query).Records {
		list = append(list, r.String())
	}
	return list
}

func (c *client) idOf(record string) string {
	c.t.Helper()
	for _, r := range get[struct{ Records []bind.Record }](c, "/api/zones/example.test/records").Records {
		if r.String() == record {
			return r.ID
		}
	}
	c.t.Fatalf("there is no record %s", record)
	return ""
}

func (c *client) expectRecords(query string, want ...string) {
	c.t.Helper()
	if got := c.records(query); !slices.Equal(got, want) {
		c.t.Errorf("the records are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestZones(t *testing.T) {
	c, zones := zoneClient(t)
	list := func(want string) {
		t.Helper()
		if res := c.expect(200, "", "GET", "/api/zones", ""); res.body != `{"zones":[`+want+"]}\n" {
			t.Errorf("the list is %s", res.body)
		}
	}
	list(`{"name":"example.test","serial":7,"records":4}`)

	detail := func(name string, ttl int, soa string, records int, warnings string) string {
		return fmt.Sprintf(`{"name":%q,"file":%q,"default_ttl":%d,"soa":%s,"records":%d,"warnings":[%s]}`+"\n",
			name, zones.File(name), ttl, soa, records, warnings)
	}
	res := c.expect(201, "", "POST", "/api/zones", `{"name": "New.test.", "records": [
		{"name": "new.test.", "type": "ns", "data": ["ns1"]},
		{"name": "ns1", "ttl": 60, "type": "A", "data": ["192.0.2.3"]},
		{"name": "@", "ttl": null, "type": "TXT", "data": ["warn me"]}]}`)
	want := detail("new.test", 3600, `{"mname":"ns1.new.test.","rname":"hostmaster.new.test.","serial":1,`+
		`"refresh":14400,"retry":3600,"expire":1209600,"minimum":3600}`, 3,
		`"new.test/MX 'mail.new.test' has no address records (A or AAAA)"`)
	if res.body != want {
		t.Errorf("got\n%s\nwant\n%s", res.body, want)
	}
	if res := c.expect(200, "", "GET", "/api/zones/new.test", ""); res.body != want {
		t.Errorf("got\n%s\nwant\n%s", res.body, want)
	}
	list(`{"name":"example.test","serial":7,"records":4},{"name":"new.test","serial":1,"records":3}`)

	// What the request leaves out stays the same.
	res = c.expect(200, "", "PUT", "/api/zones/example.test", `{"soa": {"rname": "joe.example.net.", "minimum": 0}}`)
	want = detail("example.test", 3600, `{"mname":"ns.example.net.","rname":"joe.example.net.","serial":8,`+
		`"refresh":14400,"retry":3600,"expire":1209600,"minimum":0}`, 4, "")
	if res.body != want {
		t.Errorf("got\n%s\nwant\n%s", res.body, want)
	}
	res = c.expect(200, "", "PUT", "/api/zones/example.test",
		`{"default_ttl": 0, "soa": {"mname": "ns2.example.net.", "refresh": 1, "retry": 2, "expire": 3}}`)
	want = detail("example.test", 0, `{"mname":"ns2.example.net.","rname":"joe.example.net.","serial":9,`+
		`"refresh":1,"retry":2,"expire":3,"minimum":0}`, 4, "")
	if res.body != want {
		t.Errorf("got\n%s\nwant\n%s", res.body, want)
	}

	res = c.expect(201, "", "POST", "/api/zones", `{"name": "2.0.192.in-addr.arpa", "default_ttl": 60,
		"soa": {"rname": "joe.example.net.", "retry": 7}, "records": [{"name": "@", "type": "NS", "data": ["ns.example.net."]}]}`)
	want = detail("2.0.192.in-addr.arpa", 60, `{"mname":"ns.example.net.","rname":"joe.example.net.","serial":1,`+
		`"refresh":14400,"retry":7,"expire":1209600,"minimum":3600}`, 1, "")
	if res.body != want {
		t.Errorf("got\n%s\nwant\n%s", res.body, want)
	}

	if res := c.expect(204, "", "DELETE", "/api/zones/example.test", ""); res.body != "" {
		t.Errorf("DELETE answers %s", res.body)
	}
	c.expect(404, "zone_not_found", "GET", "/api/zones/example.test", "")
	c.expect(204, "", "DELETE", "/api/zones/NEW.test.", "")
	c.expect(204, "", "DELETE", "/api/zones/2.0.192.in-addr.arpa", "")
	list("")
	if data, err := os.ReadFile(zones.Conf.ZoneConf); err != nil || len(data) != 0 {
		t.Errorf("%v, the statements are\n%s", err, data)
	}
}

func TestZoneWithoutStatement(t *testing.T) {
	c, zones := zoneClient(t)
	write(t, zones.Conf.ZoneConf, "")
	warnings := get[struct{ Warnings []string }](c, "/api/zones/example.test").Warnings
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "named does not know this zone. Add this line to "+zones.Conf.ZoneConf+": zone ") {
		t.Errorf("the warnings are %q", warnings)
	}

	write(t, zones.Conf.Path, "")
	res := c.expect(409, "config_unsupported", "POST", "/api/zones", `{"name": "new.test", "records": [{"name": "@", "type": "NS", "data": ["ns.example.net."]}]}`)
	if want := `Add this line to it: include \"` + zones.Conf.ZoneConf + `\";`; !strings.Contains(res.body, want) {
		t.Errorf("got %s", res.body)
	}
	c.expect(409, "config_unsupported", "DELETE", "/api/zones/example.test", "")
	c.expect(200, "", "GET", "/api/zones/example.test/records", "")
	c.expect(404, "zone_not_found", "GET", "/api/zones/new.test", "")
}

// A file that bindhole cannot read must not hide the others.
func TestZonesListsBrokenFiles(t *testing.T) {
	c, zones := zoneClient(t)
	file := zones.File("a.test")
	write(t, file, "$INCLUDE other\n")
	message := "bindhole cannot edit " + file + ": line 1: $INCLUDE is not supported."
	want := fmt.Sprintf(`{"zones":[{"name":"a.test","error":%q},{"name":"example.test","serial":7,"records":4}]}`+"\n", message)
	if res := c.expect(200, "", "GET", "/api/zones", ""); res.body != want {
		t.Errorf("got\n%s\nwant\n%s", res.body, want)
	}
	for _, request := range [][2]string{
		{"GET", "/api/zones/a.test"}, {"DELETE", "/api/zones/a.test"}, {"GET", "/api/zones/a.test/records"},
	} {
		if res := c.expect(409, "zone_unsupported", request[0], request[1], ""); !strings.Contains(res.body, message) {
			t.Errorf("%s: got %s", request, res.body)
		}
	}
}

func TestRecords(t *testing.T) {
	c, zones := zoneClient(t)
	all := []string{"@ NS ns.example.net.", "www 300 A 192.0.2.1", "www 300 A 192.0.2.2", `www HINFO "PC" "none"`}
	c.expectRecords("", all...)
	c.expectRecords("?name=www&type=A", all[1:3]...)
	c.expectRecords("?name=WWW.example.test.&type=hinfo", all[3])
	c.expectRecords("?type=NS", all[0])
	if res := c.expect(200, "", "GET", "/api/zones/example.test/records?name=w", ""); res.body != `{"records":[]}`+"\n" {
		t.Errorf("got %s", res.body)
	}

	const path = "/api/zones/example.test/records"
	res := c.expect(201, "", "POST", path, `{"name": "mail", "type": "mx", "data": ["10", "mail.example.net."]}`)
	id := c.idOf("mail MX 10 mail.example.net.")
	if want := `{"id":"` + id + `","name":"mail","ttl":null,"type":"MX","data":["10","mail.example.net."]}` + "\n"; res.body != want {
		t.Errorf("got\n%s\nwant\n%s", res.body, want)
	}

	// Programs can send a record back the way they got it.
	res = c.expect(200, "", "PUT", path+"/"+id, strings.Replace(res.body, `"10"`, `"20"`, 1))
	if c.idOf("mail MX 20 mail.example.net.") == id || strings.Contains(res.body, id) {
		t.Error("the record still has its old ID")
	}
	c.expect(404, "record_not_found", "PUT", path+"/"+id, res.body)
	c.expect(404, "record_not_found", "DELETE", path+"/"+id, "")
	c.expect(200, "", "PUT", path+"/"+c.idOf("www 300 A 192.0.2.1"), `{"name": "www", "ttl": 60, "type": "A", "data": ["192.0.2.9"]}`)
	c.expect(204, "", "DELETE", path+"/"+c.idOf("@ NS ns.example.net."), "")
	c.expectRecords("", "www 60 A 192.0.2.9", "www 60 A 192.0.2.2", `www HINFO "PC" "none"`, "mail MX 20 mail.example.net.")

	want := strings.NewReplacer(
		"hostmaster 7", "hostmaster 11", "\tIN\tNS\tns.example.net.\n", "",
		"300", "60", "192.0.2.1\n", "192.0.2.9\n",
		"\"none\"\n", "\"none\"\nmail\tIN\tMX\t20 mail.example.net.\n").Replace(testZone)
	data, err := os.ReadFile(zones.File("example.test"))
	if err != nil || string(data) != want {
		t.Errorf("%v, the file is\n%s\nwant\n%s", err, data, want)
	}
}

func TestRecordBatch(t *testing.T) {
	c, zones := zoneClient(t)
	const path = "/api/zones/example.test/records:batch"
	www1, www2 := c.idOf("www 300 A 192.0.2.1"), c.idOf("www 300 A 192.0.2.2")
	res := c.expect(200, "", "POST", path, `{"changes": [
		{"action": "delete", "id": "`+www1+`"},
		{"action": "replace", "id": "`+www2+`",
			"record": {"name": "www", "ttl": 60, "type": "A", "data": ["192.0.2.3"]}},
		{"action": "create", "record": {"name": "mail", "type": "A", "data": ["192.0.2.25"]}},
		{"action": "upsert",
			"records": [{"name": "mail", "type": "AAAA", "data": ["2001:db8::25"]}]}]}`)
	var answer struct{ Records []bind.Record }
	if err := json.Unmarshal([]byte(res.body), &answer); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range answer.Records {
		got = append(got, r.String())
	}
	want := []string{"www 60 A 192.0.2.3", "mail A 192.0.2.25", "mail AAAA 2001:db8::25"}
	if !slices.Equal(got, want) || answer.Records[0].ID != c.idOf("www 60 A 192.0.2.3") {
		t.Errorf("the answer is %s", res.body)
	}
	c.expectRecords("", append([]string{"@ NS ns.example.net.", want[0], `www HINFO "PC" "none"`},
		want[1:]...)...)

	// The whole batch is one change of the zone.
	z, err := zones.Get("example.test")
	if err != nil || z.SOA().Serial != 8 {
		t.Errorf("the serial is %d, %v", z.SOA().Serial, err)
	}
}

// If one change of a batch fails, or named would not load the zone, the file
// stays as it is.
func TestRecordBatchRefused(t *testing.T) {
	c, zones := zoneClient(t)
	const path = "/api/zones/example.test/records:batch"
	ok := `{"action": "create", "record": {"name": "a", "type": "A", "data": ["192.0.2.7"]}}`
	txt := func(value string) string {
		return `{"action": "create", "record": {"name": "t", "type": "TXT", "data": ["` + value + `"]}}`
	}
	for _, tc := range []struct {
		status    int
		key, body string
	}{
		{400, "invalid_batch", `{"changes": []}`},
		{400, "bad_json", `[]`},
		{404, "record_not_found", `{"changes": [` + ok + `, {"action": "delete", "id": "x"}]}`},
		{409, "record_exists", `{"changes": [` + ok + `, ` + ok + `]}`},
		{422, "zone_rejected", `{"changes": [` + ok + `, ` + txt("reject me") + `]}`},
		{413, "too_large", `{"changes": [` + txt(strings.Repeat("x", 1<<20)) + `]}`},
	} {
		c.expect(tc.status, tc.key, "POST", path, tc.body)
	}
	c.expect(404, "zone_not_found", "POST", "/api/zones/other.test/records:batch", `{"changes": [`+ok+`]}`)
	data, err := os.ReadFile(zones.File("example.test"))
	if err != nil || string(data) != testZone {
		t.Errorf("%v, the file is\n%s", err, data)
	}
}

// A batch can be larger than the other requests.
func TestLargeRecordBatch(t *testing.T) {
	c, _ := zoneClient(t)
	var changes []string
	for i := range 500 {
		changes = append(changes, fmt.Sprintf(
			`{"action":"create","record":{"name":"t%d","type":"TXT","data":[%q]}}`, i, strings.Repeat("x", 100)))
	}
	body := `{"changes":[` + strings.Join(changes, ",") + `]}`
	if len(body) <= maxBodySize {
		t.Fatalf("the body has only %d bytes", len(body))
	}
	c.expect(200, "", "POST", "/api/zones/example.test/records:batch", body)
	if got := len(c.records("?type=TXT")); got != 500 {
		t.Errorf("the zone has %d of the records", got)
	}
}

func TestZoneErrors(t *testing.T) {
	c, zones := zoneClient(t)
	const records = "/api/zones/example.test/records"
	ns := `"records": [{"name": "@", "type": "NS", "data": ["ns.example.net."]}]`
	www := `{"name": "www", "type": "A", "data": ["192.0.2.1"]}`
	for _, tc := range []struct {
		status             int
		key, method, path  string
		body, messageStart string
	}{
		{404, "zone_not_found", "GET", "/api/zones/other.test", "", `There is no zone \"other.test\".`},
		{404, "zone_not_found", "GET", "/api/zones/..%2Fexample.test", "", "There is no zone"},
		{404, "zone_not_found", "PUT", "/api/zones/other.test", "{}", "There is no zone"},
		{404, "zone_not_found", "DELETE", "/api/zones/other.test", "", "There is no zone"},
		{404, "zone_not_found", "GET", "/api/zones/other.test/records", "", "There is no zone"},
		{404, "zone_not_found", "POST", "/api/zones/other.test/records", www, "There is no zone"},
		{404, "record_not_found", "DELETE", records + "/x", "", "There is no such record."},

		{400, "invalid_zone", "POST", "/api/zones", `{"name": "../x", ` + ns + `}`, `\"../x\" is not a valid name for a zone.`},
		{400, "invalid_zone", "POST", "/api/zones", `{}`, `\"\" is not a valid name for a zone.`},
		{400, "invalid_zone", "POST", "/api/zones", `{"name": "new.test"}`, "The zone needs an NS record"},
		{400, "invalid_zone", "POST", "/api/zones", `{"name": "8.b.d.0.1.0.0.2.ip6.arpa", ` + ns + `}`, "Wrong rname: the name is missing."},
		{400, "invalid_zone", "PUT", "/api/zones/example.test", `{"soa": {"mname": "192.0.2.1"}}`, "Wrong mname: "},
		{400, "invalid_zone", "PUT", "/api/zones/example.test", `{"default_ttl": 4294967295}`, "The default TTL must not be more than"},
		{400, "invalid_record", "POST", records, `{"name": "www", "type": "A", "data": ["1.2.3"]}`, "Wrong address: "},
		{400, "invalid_record", "POST", records, `{}`, "Wrong name: "},
		{400, "invalid_record", "PUT", records + "/" + c.idOf("www 300 A 192.0.2.1"), `{"name": "www", "type": "A"}`, "The data of A records are: address."},

		{409, "zone_exists", "POST", "/api/zones", `{"name": "EXAMPLE.test", ` + ns + `}`, "There is already a zone"},
		{409, "record_exists", "POST", records, www, "The zone has this record already."},
		{409, "record_read_only", "DELETE", records + "/" + c.idOf(`www HINFO "PC" "none"`), "", "bindhole cannot edit this HINFO record."},

		{422, "zone_rejected", "POST", records, `{"name": "a", "type": "TXT", "data": ["reject me"]}`,
			"named would not load this zone: line 7: near 'reject me': syntax error."},

		// Nothing in a request may be ignored without a word.
		{400, "bad_json", "PUT", "/api/zones/example.test", `{"soa": {"serial": 9}}`, `Cannot read the request body: json: unknown field \"serial\"`},
		{400, "bad_json", "PUT", "/api/zones/example.test", `{"ttl": 9}`, "Cannot read the request body: "},
		{400, "bad_json", "POST", "/api/zones", `{"name": "new.test", "zone": "x"}`, "Cannot read the request body: "},
		{400, "bad_json", "POST", records, `{"name": "a", "ttl": -1, "type": "A", "data": ["192.0.2.1"]}`, "Cannot read the request body: "},
		{400, "bad_json", "POST", records, `{"name": "a", "type": "A", "data": "192.0.2.1"}`, "Cannot read the request body: "},
	} {
		res := c.expect(tc.status, tc.key, tc.method, tc.path, tc.body)
		if want := `"message":"` + tc.messageStart; !strings.Contains(res.body, want) {
			t.Errorf("%s %s %s: got %s, want %s", tc.method, tc.path, tc.body, res.body, want)
		}
	}
	data, err := os.ReadFile(zones.File("example.test"))
	if err != nil || string(data) != testZone {
		t.Errorf("a failed request has an effect: %v\n%s", err, data)
	}

	// This is not the fault of the request.
	zones.Checkzone.Path = "/nonexistent/named-checkzone"
	res := c.expect(500, "internal_error", "POST", records, `{"name": "a", "type": "A", "data": ["192.0.2.1"]}`)
	if !strings.Contains(res.body, "/nonexistent/named-checkzone: no such file") {
		t.Errorf("the answer does not give the reason: %s", res.body)
	}
	c.expect(200, "", "GET", "/api/zones/example.test", "") // the missing checker is only a warning here
	zones.Dir = "/dev/null"
	c.expect(500, "internal_error", "GET", "/api/zones", "")
}

// The log shows who has changed what.
func TestZoneLog(t *testing.T) {
	c, zones := zoneClient(t)
	var out bytes.Buffer
	log.SetOutput(&out)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		log.SetFlags(log.LstdFlags)
	})

	const zone, records = "/api/zones/example.test", "/api/zones/example.test/records"
	c.expect(201, "", "POST", records, `{"name": "a", "type": "TXT", "data": ["x\" y"]}`)
	c.expect(200, "", "PUT", records+"/"+c.idOf(`a TXT x" y`), `{"name": "a", "ttl": 60, "type": "A", "data": ["192.0.2.3"]}`)
	c.expect(204, "", "DELETE", records+"/"+c.idOf("a 60 A 192.0.2.3"), "")
	c.expect(200, "", "PUT", zone, `{"default_ttl": 60}`)
	c.expect(400, "invalid_record", "POST", records, `{}`) // refused, so not worth a log line
	c.expect(204, "", "DELETE", zone, "")
	c.expect(201, "", "POST", "/api/zones", `{"name": "example.test", "records": [{"name": "@", "type": "NS", "data": ["ns.example.net."]}]}`)
	zones.Checkzone.Path = "/nonexistent/x"
	c.expect(500, "internal_error", "PUT", zone, `{"default_ttl": 60}`)

	want := `INFO record added zone=example.test serial=8 client=127.0.0.1 record="a TXT x\" y"
INFO record changed zone=example.test serial=9 client=127.0.0.1 record="a 60 A 192.0.2.3"
INFO record deleted zone=example.test serial=10 client=127.0.0.1 record="a 60 A 192.0.2.3"
INFO zone settings changed zone=example.test serial=11 client=127.0.0.1
INFO zone deleted zone=example.test serial=11 client=127.0.0.1
INFO zone created zone=example.test serial=12 client=127.0.0.1
ERROR request failed method=PUT path=/api/zones/example.test client=127.0.0.1 error="named-checkzone: fork/exec /nonexistent/x: no such file or directory"
`
	if got := out.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Saving what is there already leaves the zone as it was, and named has nothing to read.
func TestEmptySaveChangesNothing(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	c.mustLogin(testPassword)
	c.expect(201, "", "POST", "/api/zones",
		`{"name": "new.test", "records": [{"name": "@", "type": "NS", "data": ["ns.example.net."]}]}`)
	c.expect(204, "", "POST", "/api/bind/reload", "")

	c.expect(200, "", "PUT", "/api/zones/new.test", `{}`)

	if res := c.expect(200, "", "GET", "/api/info", ""); !strings.Contains(res.body, `"pending":""`) {
		t.Errorf("info is %s", res.body)
	}
}

// during calls f before the first part of a body arrives, as from a slow client.
type during struct {
	f    func()
	body io.Reader
}

func (d *during) Read(p []byte) (int, error) {
	if f := d.f; f != nil {
		d.f = nil
		f()
	}
	return d.body.Read(p)
}

// Two changes of some of the defaults at once must both stay.
func TestDefaultsChangedAtOnce(t *testing.T) {
	handler := New(options(t))
	put := func(body io.Reader) response {
		local := net.TCPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:8080"))
		ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, local)
		r := httptest.NewRequestWithContext(ctx, "PUT", "/api/zone-defaults", body)
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("Authorization", "Bearer "+testToken)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return response{w.Code, w.Header(), w.Body.String()}
	}
	other := func() {
		if res := put(strings.NewReader(`{"retry": 300}`)); res.status != 200 {
			t.Errorf("the other change: got %d %s", res.status, res.body)
		}
	}

	res := put(&during{other, strings.NewReader(`{"refresh": 900}`)})

	both := strings.Contains(res.body, `"retry":300`) && strings.Contains(res.body, `"refresh":900`)
	if res.status != 200 || !both {
		t.Errorf("got %d %s", res.status, res.body)
	}
}
