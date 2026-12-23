package bind

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeDig prints a file of testdata, and returns the arguments that it got.
func fakeDig(t *testing.T, output, exit string) (Dig, func() string) {
	t.Helper()
	path, err := filepath.Abs("testdata/fake-dig.sh")
	if err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKE_DIG_ARGS", args)
	t.Setenv("FAKE_DIG_STDOUT", "testdata/"+output)
	t.Setenv("FAKE_DIG_EXIT", exit)
	return Dig{Path: path}, func() string {
		data, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(data)), " ")
	}
}

var testServer = netip.MustParseAddrPort("127.0.0.1:53")

func TestAsk(t *testing.T) {
	// The files are real output of the BIND in Debian 13.
	for _, tc := range []struct{ file, want string }{
		{"dig-alias.txt", `{"server":"127.0.0.1:53","status":"NOERROR","authoritative":true,` +
			`"records":[{"name":"alias.example.test.","ttl":300,"type":"CNAME","data":"www.example.test."},` +
			`{"name":"www.example.test.","ttl":300,"type":"A","data":"192.0.2.2"}],"authority":[]}`},
		{"dig-txt.txt", `{"server":"127.0.0.1:53","status":"NOERROR","authoritative":true,` +
			`"records":[{"name":"any.example.test.","ttl":300,"type":"TXT",` +
			`"data":"\"wild  card\" \"two ; strings \\\"quoted\\\"\""}],"authority":[]}`},
		{"dig-nodata.txt", `{"server":"127.0.0.1:53","status":"NOERROR","authoritative":true,"records":[],` +
			`"authority":[{"name":"example.test.","ttl":60,"type":"SOA",` +
			`"data":"ns1.example.test. admin.example.test. 1 3600 600 86400 60"}]}`},
		{"dig-referral.txt", `{"server":"127.0.0.1:53","status":"NOERROR","authoritative":false,"records":[],` +
			`"authority":[{"name":"sub.example.test.","ttl":300,"type":"NS","data":"ns.sub.example.test."}]}`},
		{"dig-refused.txt", `{"server":"127.0.0.1:53","status":"REFUSED","authoritative":false,` +
			`"records":[],"authority":[]}`},
	} {
		dig, args := fakeDig(t, tc.file, "0")
		answer, err := dig.Ask(t.Context(), testServer, "example.test", "www", "a")
		if got := jsonOf(t, answer); got != tc.want || err != nil {
			t.Errorf("%s: %v\ngot  %s\nwant %s", tc.file, err, got, tc.want)
		}
		want := "-r @127.0.0.1 -p 53 +tcp +norecurse +tries=1 +time=5 +noall +comments " +
			"+answer +authority -q www.example.test. -t A"
		if got := args(); got != want {
			t.Errorf("%s: dig got %s", tc.file, got)
		}
	}
}

func TestAskFails(t *testing.T) {
	dig, _ := fakeDig(t, "dig-no-listener.txt", "9")
	_, err := dig.Ask(t.Context(), testServer, "example.test", "@", "SOA")
	wantError(t, "no listener", err, NoAnswer, "named does not answer at 127.0.0.1:53: "+
		"Connection to 127.0.0.1#5300(127.0.0.1) for example.test. failed: connection refused.")

	for _, tc := range []struct{ name, rtype, message string }{
		{"www", "ANY", `bindhole cannot ask for the type "ANY".`},
		{"www.example.net.", "A", "Wrong name: "},
		{"-x", "A", "Wrong name: "},
		{"", "A", "Wrong name: "},
	} {
		_, err := dig.Ask(t.Context(), testServer, "example.test", tc.name, tc.rtype)
		wantError(t, tc.name+" "+tc.rtype, err, InvalidRecord, tc.message)
	}

	dig, _ = fakeDig(t, "dig-no-listener.txt", "1")
	if _, err := dig.Ask(t.Context(), testServer, "example.test", "www", "A"); err == nil ||
		!strings.HasPrefix(err.Error(), "run dig: exit status 1") {
		t.Errorf("a broken dig: %v", err)
	}
}

func TestLocalAddress(t *testing.T) {
	for options, want := range map[string]string{
		"":                                      "127.0.0.1:53",
		"listen-on { any; };":                   "127.0.0.1:53",
		"listen-on port 5353 { localhost; };":   "127.0.0.1:5353",
		"listen-on { 192.0.2.1; };":             "192.0.2.1:53",
		"listen-on { !127.0.0.1; 192.0.2.1; };": "192.0.2.1:53",
		"listen-on port 54 { 127.0.0.0/8; };":   "127.0.0.1:54",
		"listen-on { 10.0.0.0/8; };":            "[::1]:53",
		"listen-on { none; };":                  "[::1]:53",
		"listen-on { none; }; listen-on-v6 port 55 { any; };":         "[::1]:55",
		"listen-on { none; }; listen-on-v6 { 2001:db8::1; };":         "[2001:db8::1]:53",
		"listen-on { none; }; listen-on-v6 { none; };":                "127.0.0.1:53",
		"listen-on port 1 { any; }; listen-on port 2 { 127.0.0.1; };": "127.0.0.1:53",
	} {
		c := &NamedConf{Path: filepath.Join(t.TempDir(), "named.conf")}
		writeFile(t, c.Path, "options { "+options+" };\n")
		if got := c.LocalAddress().String(); got != want {
			t.Errorf("%s: got %s, want %s", options, got, want)
		}
	}
	missing := &NamedConf{Path: "/nonexistent/named.conf"}
	if got := missing.LocalAddress().String(); got != "127.0.0.1:53" {
		t.Errorf("without a file: got %s", got)
	}
}
