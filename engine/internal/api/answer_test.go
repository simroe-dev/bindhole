package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bindhole/engine/internal/program"
)

// fakeDig writes a dig that always answers with the script body.
func fakeDig(t *testing.T, body string) program.Dig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dig")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return program.Dig{Path: path}
}

func TestRecordTest(t *testing.T) {
	o := options(t)
	o.Dig = fakeDig(t, `printf '%s\n' ';; ->>HEADER<<- opcode: QUERY, status: NXDOMAIN, id: 1' \
	';; flags: qr aa; QUERY: 1'`)
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)

	const answer = "/api/zones/example.test/answer"
	res := c.expect(200, "", "GET", answer+"?name=nope&type=A", "")
	const want = `{"server":"127.0.0.1:53","status":"NXDOMAIN","authoritative":true,` +
		`"records":[],"authority":[]}`
	if strings.TrimSpace(res.body) != want {
		t.Errorf("got %s", res.body)
	}
	c.expect(400, "invalid_record", "GET", answer+"?name=www&type=ANY", "")
	c.expect(404, "zone_not_found", "GET", "/api/zones/other.test/answer?name=@&type=A", "")

	o.Dig = fakeDig(t, "echo ';; no servers could be reached'; exit 9")
	c = newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	c.expect(502, "no_answer", "GET", answer+"?name=www&type=A", "")
}
