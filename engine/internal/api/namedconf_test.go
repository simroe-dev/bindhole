package api

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
)

func TestOptions(t *testing.T) {
	c, zones := zoneClient(t)
	conf := zones.Conf.Path
	answer := func(options, readOnly, warnings string) string {
		return fmt.Sprintf(`{"file":%q,"options":{%s},"read_only":{%s},"warnings":[%s],`+
			`"closed_by_default":["allow-transfer","hostname","version"]}`+"\n", conf, options, readOnly, warnings)
	}
	const nothing = `"allow-query":null,"allow-recursion":null,"allow-transfer":null,"hostname":null,"listen-on":null,"listen-on-v6":null,"querylog":null,"rate-limit":null,"recursion":false,"server-id":null,"version":null`
	if res := c.expect(200, "", "GET", "/api/config/named", ""); res.body != answer(nothing, "", "") {
		t.Errorf("got %s", res.body)
	}

	// What the request leaves out stays the same.
	const some = `"allow-query":["192.0.2.0/24","!198.51.100.1"],"allow-recursion":null,"allow-transfer":null,"hostname":null,` +
		`"listen-on":{"port":5353,"addresses":["192.0.2.1"]},"listen-on-v6":null,"querylog":null,"rate-limit":null,"recursion":false,"server-id":null,"version":"warn me"`
	res := c.expect(200, "", "PUT", "/api/config/named", `{"options": {"allow-query": ["192.0.2.0/24", "!198.51.100.1"],
		"listen-on": {"port": 5353, "addresses": ["192.0.2.1"]}, "version": "warn me"}}`)
	warning := fmt.Sprintf("%q", conf+":5: option 'warn me' is deprecated")
	if res.body != answer(some, "", warning) {
		t.Errorf("got %s", res.body)
	}
	data, err := os.ReadFile(conf)
	if want := "options {\n\trecursion no;\n\tlisten-on port 5353 { 192.0.2.1; };\n\tallow-query { 192.0.2.0/24; !198.51.100.1; };\n" +
		"\tversion \"warn me\";\n};\ninclude \"" + zones.Conf.ZoneConf + "\";\n"; err != nil || string(data) != want {
		t.Errorf("%v, the file is\n%s\nwant\n%s", err, data, want)
	}

	// Programs can send the options back the way they got them, but a null
	// closes what is closed by default.
	closed := strings.NewReplacer(`"allow-transfer":null`, `"allow-transfer":["none"]`, `"hostname":null`, `"hostname":"none"`)
	want := answer(closed.Replace(some), "", warning)
	if res := c.expect(200, "", "PUT", "/api/config/named", `{"options": {`+some+`}}`); res.body != want {
		t.Errorf("got %s", res.body)
	}
	want = answer(strings.Replace(closed.Replace(nothing), `"version":null`, `"version":"none"`, 1), "", "")
	if res := c.expect(200, "", "PUT", "/api/config/named", `{"options": {`+nothing+`}}`); res.body != want {
		t.Errorf("got %s", res.body)
	}

	write(t, conf, "options { version x; };\n")
	if res := c.expect(200, "", "GET", "/api/config/named", ""); res.body != answer(strings.NewReplacer("false", "null", `,"version":null`, "").Replace(nothing),
		`"version":"version x;"`, "") {
		t.Errorf("got %s", res.body)
	}
}

func TestOptionErrors(t *testing.T) {
	c, zones := zoneClient(t)
	const path = "/api/config/named"
	const text = "options { listen-on { any; }; listen-on { none; }; };\n"
	write(t, zones.Conf.Path, text)
	for _, tc := range []struct {
		status             int
		key                string
		body, messageStart string
	}{
		{400, "invalid_option", `{"options": {"dnssec-validation": "no"}}`, `bindhole cannot edit the option \"dnssec-validation\", only listen-on, `},
		{400, "invalid_option", `{"options": {"recursion": "no"}}`, "Wrong recursion: it must be true, false or null."},
		{409, "option_read_only", `{"options": {"listen-on": null}}`, "bindhole cannot edit this, change it by hand: listen-on { any; }; listen-on { none; };"},
		{422, "config_rejected", `{"options": {"version": "reject me"}}`, "named would not accept this configuration: " + zones.Conf.Path + ":1: "},
		{400, "bad_json", `{"options": ["recursion"]}`, "Cannot read the request body: "},
		{400, "bad_json", `{"recursion": true}`, "Cannot read the request body: "},
	} {
		res := c.expect(tc.status, tc.key, "PUT", path, tc.body)
		if want := `"message":"` + tc.messageStart; !strings.Contains(res.body, want) {
			t.Errorf("%s: got %s, want %s", tc.body, res.body, want)
		}
	}
	if data, err := os.ReadFile(zones.Conf.Path); err != nil || string(data) != text {
		t.Errorf("a failed request has an effect: %v\n%s", err, data)
	}

	write(t, zones.Conf.Path, "")
	c.expect(409, "config_unsupported", "GET", path, "")
	c.expect(409, "config_unsupported", "PUT", path, `{"options": {"recursion": true}}`)
	if err := os.Remove(zones.Conf.Path); err != nil {
		t.Fatal(err)
	}
	c.expect(500, "internal_error", "GET", path, "")
	c.expect(500, "internal_error", "PUT", path, "{}")
}

func TestNamedLog(t *testing.T) {
	o := options(t)
	named := &fakeNamed{}
	o.Named = named
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	var out bytes.Buffer
	log.SetOutput(&out)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		log.SetFlags(log.LstdFlags)
	})

	const path = "/api/config/named"
	c.expect(200, "", "PUT", path, `{"options": {"version": "x", "recursion": null}}`)
	c.expect(200, "", "PUT", path, `{"options": {"version": "x", "recursion": null}}`) // changes nothing
	c.expect(200, "", "PUT", path, `{"options": {}}`)
	c.expect(200, "", "PUT", path, `{}`)
	c.expect(400, "invalid_option", "PUT", path, `{"options": {"x": 1}}`)
	c.expect(204, "", "POST", "/api/bind/reconfig", "")
	named.err = errors.New("named is away")
	c.expect(502, "command_failed", "POST", "/api/bind/reload", "")
	write(t, o.Conf.Path, "reject me\n")
	c.expect(422, "config_rejected", "POST", "/api/bind/restart", "")

	want := `INFO options of named changed client=127.0.0.1 options="recursion removed; version \"x\""
INFO command for named done command=reconfig client=127.0.0.1
ERROR command for named failed command=reload client=127.0.0.1 error="named is away"
`
	if got := out.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
