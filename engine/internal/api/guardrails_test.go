package api

import (
	"strings"
	"testing"

	"bindhole/engine/internal/bind"
)

func TestGuardrailsUnlessConfirmed(t *testing.T) {
	c, _ := zoneClient(t)
	const records = "/api/zones/example.test/records"
	const delegation = `{"name":"www","type":"NS","data":["ns.example.net."]}`
	res := c.expect(409, "guardrail", "POST", records, delegation)
	if !strings.Contains(res.body, "would hide these records from clients: www A, www HINFO.") {
		t.Errorf("the answer is %s", res.body)
	}
	c.expect(409, "guardrail", "POST", records+"?ignore_guardrails=1", delegation)
	c.expect(201, "", "POST", records+"?ignore_guardrails=true", delegation)
	// The list then says what is wrong with the records that the delegation hides.
	const problem = `"problem":"Hidden: www is delegated`
	if res := c.expect(200, "", "GET", records+"?name=www&type=A", ""); !strings.Contains(res.body, problem) {
		t.Errorf("the hidden records are %s", res.body)
	}
	if res := c.expect(200, "", "GET", records+"?name=www&type=NS", ""); strings.Contains(res.body, "problem") {
		t.Errorf("the delegation is %s", res.body)
	}

	const zone = `{"name":"new.test","records":[
		{"name":"@","type":"NS","data":["ns.example.net."]},
		{"name":"sub","type":"NS","data":["ns.example.net."]},
		{"name":"sub","type":"TXT","data":["hidden"]}]}`
	c.expect(409, "guardrail", "POST", "/api/zones", zone)
	c.expect(201, "", "POST", "/api/zones?ignore_guardrails=true", zone)
}

func TestZoneDefaults(t *testing.T) {
	c, _ := zoneClient(t)
	const path = "/api/zone-defaults"
	c.expectBody(path, `{"name_servers":[],"rname":"","default_ttl":3600,"refresh":14400,`+
		`"retry":3600,"expire":1209600,"minimum":3600}`)
	c.expect(400, "invalid_zone", "PUT", path, `{"name_servers":["ns1"]}`)
	c.expect(400, "bad_json", "PUT", path, `{"serial":1}`)
	c.expect(200, "", "PUT", path,
		`{"name_servers":["ns1.example.net.","ns2.example.net."],"default_ttl":600}`)
	d := get[bind.ZoneDefaults](c, path)
	if d.DefaultTTL != 600 || d.Refresh != 14400 || len(d.NameServers) != 2 {
		t.Errorf("the defaults are %+v", d)
	}

	// A request that says nothing gets them, and one that does keeps what it says.
	c.expect(201, "", "POST", "/api/zones", `{"name":"new.test"}`)
	zone := get[struct {
		DefaultTTL uint32 `json:"default_ttl"`
		SOA        bind.SOA
	}](c, "/api/zones/new.test")
	if zone.DefaultTTL != 600 || zone.SOA.MName != "ns1.example.net." {
		t.Errorf("new.test has %+v", zone)
	}
	c.expect(201, "", "POST", "/api/zones",
		`{"name":"own.test","records":[{"name":"@","type":"NS","data":["ns.example.org."]}]}`)
	if list := c.records(""); len(list) == 0 {
		t.Error("example.test lost its records")
	}
	own := get[struct{ Records []bind.Record }](c, "/api/zones/own.test/records").Records
	if len(own) != 1 || own[0].Data[0] != "ns.example.org." {
		t.Errorf("own.test has %v", own)
	}
}
