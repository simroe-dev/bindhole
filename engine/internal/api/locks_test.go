package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const importZone = `$TTL 300
@ SOA ns.example.net. hostmaster 5 4h 1h 2w 1h
@ NS ns.example.net.
www A 192.0.2.7
`

func jsonBody(t *testing.T, fields map[string]any) string {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// expectBody fails the test unless a GET of path answers with exactly body.
func (c *client) expectBody(path, body string) {
	c.t.Helper()
	if res := c.expect(200, "", "GET", path, ""); res.body != body+"\n" {
		c.t.Errorf("%s is %s, want %s", path, res.body, body)
	}
}

func TestLocks(t *testing.T) {
	c, _ := zoneClient(t)
	const locks = "/api/zones/example.test/locks"
	c.expectBody(locks, `{"locks":[]}`)

	const lock = `{"name":"www","type":"A","comment":"web"}`
	if res := c.expect(201, "", "POST", locks, lock); res.body != lock+"\n" {
		t.Errorf("the answer is %s", res.body)
	}
	c.expect(409, "lock_exists", "POST", locks, lock)
	c.expectBody(locks, `{"locks":[`+lock+`]}`)

	records := get[struct{ Records []listedRecord }](c, "/api/zones/example.test/records").Records
	var locked []string
	for _, r := range records {
		if r.Lock != nil && r.Lock.Comment == "web" {
			locked = append(locked, r.String())
		}
	}
	if got := strings.Join(locked, ", "); got != "www 300 A 192.0.2.1, www 300 A 192.0.2.2" {
		t.Errorf("locked are %s", got)
	}

	first := "/api/zones/example.test/records/" + c.idOf("www 300 A 192.0.2.1")
	c.expect(409, "record_locked", "DELETE", first, "")
	c.expect(409, "record_locked", "DELETE", "/api/zones/example.test", "")
	c.expect(400, "invalid_record", "POST", locks, `{"name":"www","type":"SOA"}`)
	c.expect(404, "zone_not_found", "POST", "/api/zones/other.test/locks", lock)

	c.expect(204, "", "DELETE", locks+"?name=www&type=A", "")
	c.expect(404, "lock_not_found", "DELETE", locks+"?name=www&type=A", "")
	c.expectBody(locks, `{"locks":[]}`)
	c.expect(204, "", "DELETE", first, "")
}

func TestImport(t *testing.T) {
	c, _ := zoneClient(t)
	create := func(status int, key string, fields map[string]any) response {
		t.Helper()
		return c.expect(status, key, "POST", "/api/zones", jsonBody(t, fields))
	}

	imported := create(201, "", map[string]any{"name": "new.test", "file": importZone})
	c.expectBody("/api/zones/new.test", strings.TrimSuffix(imported.body, "\n"))
	records := get[struct{ Records []listedRecord }](c, "/api/zones/new.test/records").Records
	if len(records) != 2 || records[1].String() != "www A 192.0.2.7" {
		t.Errorf("the records are %v", records)
	}

	create(400, "invalid_zone", map[string]any{"name": "a.test", "file": importZone, "default_ttl": 1})
	create(413, "too_large", map[string]any{"name": "a.test", "file": strings.Repeat("x", 1<<20+1)})
	include := importZone + "$INCLUDE /etc/passwd\n"
	res := create(400, "invalid_zone", map[string]any{"name": "a.test", "file": include})
	if !strings.Contains(res.body, "$INCLUDE is not supported") {
		t.Errorf("the answer does not give the reason: %s", res.body)
	}
}

func TestExport(t *testing.T) {
	c, zones := zoneClient(t)
	res := c.expect(200, "", "GET", "/api/zones/example.test/file", "")
	for name, want := range map[string]string{
		"Content-Type":        "text/plain; charset=utf-8",
		"Content-Disposition": `attachment; filename="example.test.zone"`,
	} {
		if got := res.header.Get(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	data, err := os.ReadFile(zones.File("example.test"))
	if err != nil {
		t.Fatal(err)
	}
	if res.body != string(data) {
		t.Errorf("the file is\n%s\nwant\n%s", res.body, data)
	}
	c.expect(404, "zone_not_found", "GET", "/api/zones/other.test/file", "")
}
