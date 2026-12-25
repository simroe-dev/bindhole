package namedconf

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/safefile"
)

func parseValues(t *testing.T, text string) map[string]json.RawMessage {
	t.Helper()
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &values); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
	return values
}

func change(t *testing.T, text, values string) (next string, changes []string, err error) {
	t.Helper()
	c := &confFile{File: safefile.File{Path: "/etc/named.conf", Text: text}, statements: mustParseConf(t, text)}
	block, ok := optionsBlock(c.statements)
	if !ok {
		t.Fatalf("there are no options in\n%s", text)
	}
	return c.changeOptions(block, parseValues(t, values), nil)
}

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReadOptions(t *testing.T) {
	for text, want := range map[string]string{
		"": `{"allow-query":null,"allow-recursion":null,"allow-transfer":null,"hostname":null,"listen-on":null,"listen-on-v6":null,"querylog":null,"rate-limit":null,"recursion":null,"server-id":null,"version":null}`,
		"listen-on { any; }; listen-on-v6 port 5353 { !::1; any; };": `{"allow-query":null,"allow-recursion":null,"allow-transfer":null,"hostname":null,` +
			`"listen-on":{"port":null,"addresses":["any"]},"listen-on-v6":{"port":5353,"addresses":["!::1","any"]},"querylog":null,"rate-limit":null,"recursion":null,"server-id":null,"version":null}`,
		`Recursion YES; version "a \"b\""; allow-query { }; allow-transfer { key k; ! 10/8; { "x y"; }; };`: `{"allow-query":[],"allow-recursion":null,` +
			`"allow-transfer":["key k","!10/8","{ \"x y\"; }"],"hostname":null,"listen-on":null,"listen-on-v6":null,"querylog":null,"rate-limit":null,"recursion":true,"server-id":null,"version":"a \"b\""}`,
		"version NONE; recursion 0; allow-recursion { any; };": `{"allow-query":null,"allow-recursion":["any"],"allow-transfer":null,"hostname":null,"listen-on":null,"listen-on-v6":null,` +
			`"querylog":null,"rate-limit":null,"recursion":false,"server-id":null,"version":"none"}`,
		`version "None";`: `{"allow-query":null,"allow-recursion":null,"allow-transfer":null,"hostname":null,"listen-on":null,"listen-on-v6":null,"querylog":null,"rate-limit":null,"recursion":null,"server-id":null,"version":"\"None\""}`,
	} {
		c := &confFile{statements: mustParseConf(t, "logging { }; acl x { any; }; OPTIONS { "+text+" }; zone y { recursion yes; };")}
		block, _ := optionsBlock(c.statements)
		o := c.readOptions(block)
		if got := jsonOf(t, o.Values); got != want || len(o.ReadOnly) != 0 || len(o.Warnings) != 0 {
			t.Errorf("%s:\ngot  %s, %q, %q\nwant %s", text, got, o.ReadOnly, o.Warnings, want)
		}
	}
}

// bindhole shows these options, but could not write them back as they are.
func TestReadOnlyOptions(t *testing.T) {
	for text, want := range map[string]string{
		"listen-on { 127.0.0.1; }; listen-on port 5353 { any; };": "listen-on",
		"listen-on port 443 tls x http y { any; };":               "listen-on",
		"listen-on tls x { any; };":                               "listen-on",
		"listen-on port 010 { any; };":                            "listen-on", // which is 8
		"listen-on port 0x35 { any; };":                           "listen-on",
		"listen-on port 65536 { any; };":                          "listen-on",
		"listen-on port { any; };":                                "listen-on",
		"listen-on any;":                                          "listen-on",
		"listen-on-v6;":                                           "listen-on-v6",
		"allow-query port 53 { any; };":                           "allow-query",
		"allow-query { caf\xe9; };":                               "allow-query",
		"allow-transfer port 853 transport tls { any; };":         "allow-transfer",
		"recursion maybe;":                                        "recursion",
		`recursion "yes";`:                                        "recursion",
		"recursion { yes; };":                                     "recursion",
		"recursion yes; recursion no;":                            "recursion",
		"version x;":                                              "version",
		"version { x; };":                                         "version",
		"version \"caf\xe9\";":                                    "version",
	} {
		before := "options { " + text + " };"
		c := &confFile{statements: mustParseConf(t, before)}
		block, _ := optionsBlock(c.statements)
		o := c.readOptions(block)
		if _, ok := o.Values[want]; ok || len(o.ReadOnly) != 1 || o.ReadOnly[want] != text || len(o.Values) != len(knownOptions)-1 {
			t.Errorf("%s: got %v, %q", text, o.Values, o.ReadOnly)
		}
		_, _, err := change(t, before, `{"`+want+`": null}`)
		wantError(t, text, err, refusal.OptionReadOnly, "change it by hand: "+text)
		if want != "recursion" {
			if _, _, err := change(t, before, `{"recursion": true}`); err != nil {
				t.Errorf("%s: changing something else fails: %v", text, err)
			}
		}
	}
}

// An edit touches as little of the file as possible, and what it writes looks
// like the lines around it.
func TestChangeKeepsLayout(t *testing.T) {
	for _, tc := range []struct {
		name, values  string
		before, after string
	}{
		{"words", `{"recursion": true, "version": "x"}`,
			"options {\n\trecursion // no\n\t\tno ; # yet\n\tversion\tnone;\n};\n",
			"options {\n\trecursion // no\n\t\tyes ; # yet\n\tversion\t\"x\";\n};\n"},
		{"version none", `{"version": "none"}`,
			"options { version \"x\"; };",
			"options { version none; };"},
		{"version \"none\" is an answer, too", `{"version": "NONE"}`,
			"options { version \"none\"; };",
			"options { version none; };"},
		{"version without blanks", `{"version": "none"}`,
			"options { version\"x\"/* y */; };",
			"options { version none /* y */; };"},
		{"a new option goes below the last one", `{"recursion": false}`,
			"options {\n\tdirectory \"/x\"; // here\n\n\t// recursion yes;\n};\n",
			"options {\n\tdirectory \"/x\"; // here\n\trecursion no;\n\n\t// recursion yes;\n};\n"},
		{"a new option after a long comment", `{"recursion": false}`,
			"options {\n  directory \"/x\"; /* a\n  b */ // c\n};\n",
			"options {\n  directory \"/x\"; /* a\n  b */ // c\n  recursion no;\n};\n"},
		{"new options on the same line", `{"recursion": false, "allow-query": ["any", "!::1"]}`,
			"options { directory \"/x\"; }; // x\n",
			"options { directory \"/x\"; allow-query { any; !::1; }; recursion no; }; // x\n"},
		{"a new option before a brace", `{"recursion": false}`,
			"options {\n\tdirectory \"/x\"; };\n",
			"options {\n\tdirectory \"/x\"; recursion no; };\n"},
		{"no option yet", `{"recursion": false}`, "options {};", "options { recursion no; };"},
		{"no option yet, but a blank", `{"recursion": false}`, "options { };", "options { recursion no; };"},
		{"no option yet, but a comment", `{"recursion": false}`, "options { /* x */ };", "options { /* x */ recursion no; };"},
		{"no option yet, but lines", `{"recursion": false, "version": "x"}`,
			"  options\n  {\n  // x\n  };\n",
			"  options\n  {\n  // x\n  \trecursion no;\n  \tversion \"x\";\n  };\n"},
		{"lines from Windows", `{"recursion": false, "version": null, "allow-query": ["any", "none"]}`,
			"options {\r\n\tversion \"x\"; // x\r\n\tallow-query {\r\n\t\tany;\r\n\t};\r\n};\r\n",
			"options {\r\n\tallow-query {\r\n\t\tany;\r\n\t\tnone;\r\n\t};\r\n\trecursion no;\r\n};\r\n"},

		{"remove a line", `{"recursion": null}`,
			"options {\n\t// below\n\trecursion no; // x /* y\n\n\tdirectory \"/x\";\n};\n",
			"options {\n\t// below\n\n\tdirectory \"/x\";\n};\n"},
		{"remove several lines", `{"allow-query": null}`,
			"options {\n\tallow-query {\n\t\tany; // x\n\t}; /* y\n\t*/\n\tdirectory \"/x\";\n};\n",
			"options {\n\tdirectory \"/x\";\n};\n"},
		{"remove the first on a line", `{"recursion": null}`,
			"options {\n\trecursion no; directory \"/x\"; // x\n};\n",
			"options {\n\tdirectory \"/x\"; // x\n};\n"},
		{"remove the last on a line", `{"recursion": null}`,
			"options {\n\tdirectory \"/x\"; recursion no; // x\n};\n",
			"options {\n\tdirectory \"/x\"; // x\n};\n"},
		{"remove after a comment", `{"recursion": null}`,
			"options {\n/* x */ recursion no;\n};\n",
			"options {\n/* x */\n};\n"},
		{"remove all", `{"recursion": null, "version": null}`,
			"options{recursion no;version none;};", "options{};"},

		{"a port", `{"listen-on": {"port": 5353, "addresses": ["any"]}}`,
			"options { listen-on { any; }; };", "options { listen-on port 5353 { any; }; };"},
		{"a port for an empty list", `{"listen-on": {"port": 5353, "addresses": []}}`,
			"options { listen-on { }; };", "options { listen-on port 5353 { }; };"},
		{"a port without a blank", `{"listen-on": {"port": 5353, "addresses": ["any"]}}`,
			"options { listen-on{any;}; };", "options { listen-on port 5353{any;}; };"},
		{"another port", `{"listen-on-v6": {"port": 5353, "addresses": ["any"]}}`,
			"options { listen-on-v6 PORT  53 /* x */ { any; }; };", "options { listen-on-v6 PORT  5353 /* x */ { any; }; };"},
		{"no port", `{"listen-on": {"port": null, "addresses": ["any", "!::"]}}`,
			"options { listen-on /* x */ port 53 // y\n { any; !::; }; };", "options { listen-on /* x */ { any; !::; }; };"},

		{"a list on one line", `{"allow-query": ["a", "c", "d"]}`,
			"options { allow-query { a; b; c; }; };", "options { allow-query { a; c; d; }; };"},
		{"another list on one line", `{"allow-query": ["x", "y"]}`,
			"options { allow-query {a; b;}; };", "options { allow-query { x; y;}; };"},
		{"an empty list", `{"allow-query": ["x", "y"]}`,
			"options { allow-query {}; };", "options { allow-query { x; y; }; };"},
		{"an empty list with lines", `{"allow-query": ["x", "y"]}`,
			"options {\n\tallow-query {\n\t};\n};", "options {\n\tallow-query {\n\t\tx; y;\n\t};\n};"},
		{"comments stay with their addresses", `{"allow-query": ["::1", "10.0.0.0/8", "any", "192.0.2.2"]}`,
			"options {\n\tallow-query { // mine\n\t\t// first\n\t\t192.0.2.1; // one\n\t\t// second\n\t\t10.0.0.0/8; // ten\n\t\t192.0.2.2; // two\n\t};\n};\n",
			"options {\n\tallow-query { // mine\n\t\t// first\n\t\t::1;\n\t\t// second\n\t\t10.0.0.0/8; // ten\n\t\tany;\n\t\t192.0.2.2; // two\n\t};\n};\n"},
		{"new first addresses", `{"allow-query": ["::1", "none", "any", "192.0.2.1"]}`,
			"options {\n\tallow-query { // mine\n\t\t// first\n\t\t192.0.2.1; // one\n\t};\n};\n",
			"options {\n\tallow-query { // mine\n\t\t::1;\n\t\tnone;\n\t\tany;\n\t\t// first\n\t\t192.0.2.1; // one\n\t};\n};\n"},
		{"new first addresses on one line", `{"allow-query": ["::1", "none", "any"]}`,
			"options { allow-query { /* mine */ any; }; };",
			"options { allow-query { ::1; none; /* mine */ any; }; };"},
		{"first address goes to the end", `{"allow-query": ["b", "c", "a"]}`,
			"options {\n\tallow-query {\n\t\ta; // A\n\t\tb; // B\n\t\tc; // C\n\t};\n};\n",
			"options {\n\tallow-query {\n\t\tb; // B\n\t\tc; // C\n\t\ta;\n\t};\n};\n"},
		{"last address goes to the front", `{"allow-query": ["c", "a", "b"]}`,
			"options {\n\tallow-query {\n\t\ta; // A\n\t\tb; // B\n\t\tc; // C\n\t};\n};\n",
			"options {\n\tallow-query {\n\t\tc;\n\t\ta; // A\n\t\tb; // B\n\t};\n};\n"},
		{"first address goes to the end, with a new one", `{"allow-query": ["x", "b", "c", "a"]}`,
			"options {\n\tallow-query {\n\t\ta; // A\n\t\tb; // B\n\t\tc; // C\n\t};\n};\n",
			"options {\n\tallow-query {\n\t\tx;\n\t\tb; // B\n\t\tc; // C\n\t\ta;\n\t};\n};\n"},
		{"several addresses on a line", `{"allow-query": ["b", "x", "c", "d", "y"]}`,
			"options {\n\tallow-query {\n\t\ta; b; // ab\n\t\tc; d; // cd\n\t};\n};\n",
			"options {\n\tallow-query {\n\t\tb; x; // ab\n\t\tc; d; y; // cd\n\t};\n};\n"},
		{"unusual addresses stay", `{"allow-query": ["{ a; !b; }", "10/8", "key \"k\""]}`,
			"options { allow-query { key \"k\"; { a; ! b; }; 10 / 8; }; };",
			"options { allow-query { { a; ! b; }; 10 / 8; key \"k\"; }; };"},
	} {
		next, changes, err := change(t, tc.before, tc.values)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if next != tc.after {
			t.Errorf("%s: got\n%s\nwant\n%s", tc.name, next, tc.after)
		}
		if len(changes) != len(parseValues(t, tc.values)) {
			t.Errorf("%s: the changes are %q", tc.name, changes)
		}

		// The same again, but there is nothing left to do.
		again, changes, err := change(t, next, tc.values)
		if err != nil || changes != nil || again != next {
			t.Errorf("%s, again: %q, %v", tc.name, changes, err)
		}
	}
}

func TestChanges(t *testing.T) {
	const before = "options { version \"x\"; recursion true; };"
	_, changes, err := change(t, before, `{"listen-on": {"port": 5353, "addresses": ["192.0.2.1", "!2001:DB8::1"]}}`)
	wantError(t, "IPv6 in listen-on", err, refusal.InvalidOption, "Wrong listen-on: 2001:DB8::1 does not work here")
	if changes != nil {
		t.Errorf("got %q", changes)
	}
	next, changes, err := change(t, before, `{"listen-on-v6": {"port": 5353, "addresses": ["!2001:DB8::1", "2001:db8:0:0::/64"]},
		"version": null, "recursion": false, "allow-query": ["any"]}`)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "changes", changes, []string{"listen-on-v6 port 5353 { !2001:db8::1; 2001:db8::/64; }", "allow-query { any; }", "recursion no", "version removed"})
	if want := "options { recursion no; listen-on-v6 port 5353 { !2001:db8::1; 2001:db8::/64; }; allow-query { any; }; };"; next != want {
		t.Errorf("got\n%s\nwant\n%s", next, want)
	}

	// These are the same as before, only spelled in another way.
	next, changes, err = change(t, before, `{"recursion": true, "version": "x", "allow-query": null}`)
	if next != before || changes != nil || err != nil {
		t.Errorf("got %s, %q, %v", next, changes, err)
	}
}

func TestChangeRejects(t *testing.T) {
	const before = `options { allow-query { 10/8; key "k"; 10.0.0.1/8; }; allow-transfer { }; version "a\"b"; };`
	for values, message := range map[string]string{
		`{"allow-query-cache": null}`: `bindhole cannot edit the option "allow-query-cache", only listen-on, listen-on-v6, allow-query, allow-transfer, recursion, version, hostname, server-id, querylog, rate-limit, allow-recursion.`,
		`{"Recursion": true}`:         `bindhole cannot edit the option "Recursion"`,

		`{"recursion": "yes"}`:                            "Wrong recursion: it must be true, false or null.",
		`{"recursion": 1}`:                                "Wrong recursion: ",
		`{"version": true}`:                               "Wrong version: it must be a text or null.",
		`{"version": "\""}`:                               "Wrong version: it must not have",
		`{"version": "\\"}`:                               "Wrong version: it must not have",
		`{"version": "a\nb"}`:                             "Wrong version: it must not have",
		`{"version": "a\u0000"}`:                          "Wrong version: it must not have",
		`{"version": "` + strings.Repeat("a", 256) + `"}`: "Wrong version: it must not have",

		`{"listen-on": ["any"]}`:                               `Wrong listen-on: it must look like {"port": 53, "addresses": ["any"]}, or be null.`,
		`{"listen-on": {"addresses": ["any"], "tls": "x"}}`:    "Wrong listen-on: it must look like",
		`{"listen-on": {"addresses": "any"}}`:                  "Wrong listen-on: it must look like",
		`{"listen-on": {"port": "53", "addresses": ["any"]}}`:  "Wrong listen-on: it must look like",
		`{"listen-on": {"port": 65536, "addresses": ["any"]}}`: "Wrong listen-on: it must look like",
		`{"listen-on": {"port": 0, "addresses": ["any"]}}`:     "Wrong listen-on: 0 is not a port.",
		`{"listen-on": {"port": 53}}`:                          "Wrong listen-on: the list is empty.",
		`{"listen-on": {}}`:                                    "Wrong listen-on: the list is empty.",
		`{"listen-on": {"addresses": []}}`:                     "Wrong listen-on: the list is empty.",
		`{"listen-on": {"addresses": ["::1"]}}`:                "Wrong listen-on: ::1 does not work here, listen-on is for IPv4 and listen-on-v6 for IPv6.",
		`{"listen-on-v6": {"addresses": ["192.0.2.0/24"]}}`:    "Wrong listen-on-v6: 192.0.2.0/24 does not work here",

		`{"allow-query": "any"}`:              `Wrong allow-query: it must be a list like ["localhost", "192.0.2.0/24"], or null.`,
		`{"allow-query": [1]}`:                "Wrong allow-query: it must be a list",
		`{"allow-query": []}`:                 `Wrong allow-query: the list is empty. If you mean no address at all, use ["none"].`,
		`{"allow-query": [null]}`:             `Wrong allow-query: "" is not an address`,
		`{"allow-query": ["192.0.2.1/24"]}`:   "Wrong allow-query: 192.0.2.1/24 is no network, the address before the slash must be 192.0.2.0.",
		`{"allow-query": ["2001:db8::1/64"]}`: "the address before the slash must be 2001:db8::.",
		// The old list has things like these, but not these ones.
		`{"allow-query": ["11/8"]}`:                        `Wrong allow-query: "11/8" is not an address, a network like 192.0.2.0/24, or the name of an ACL.`,
		`{"allow-query": ["key \"x\""]}`:                   `Wrong allow-query: "key \"x\"" is not an address`,
		`{"allow-transfer": ["10/8"]}`:                     `Wrong allow-transfer: "10/8" is not an address`,
		`{"allow-transfer": ["any; }; recursion yes; #"]}`: "is not an address",
		`{"allow-transfer": ["\"x\""]}`:                    "is not an address",
		`{"allow-transfer": ["!!any"]}`:                    "is not an address",
		`{"allow-transfer": ["! any"]}`:                    "is not an address",
		`{"allow-transfer": ["1.2.3"]}`:                    "is not an address",
		`{"allow-transfer": ["any "]}`:                     "is not an address",
		`{"allow-transfer": ["any\n"]}`:                    "is not an address",
		`{"allow-transfer": ["fe80::1%eth0"]}`:             "is not an address",
		`{"allow-transfer": ["192.0.2.0/33"]}`:             "is not an address",
		`{"allow-transfer": ["é"]}`:                        "is not an address",
	} {
		next, changes, err := change(t, before, values)
		wantError(t, values, err, refusal.InvalidOption, message)
		if next != "" || changes != nil {
			t.Errorf("%s: got %s, %q", values, next, changes)
		}
	}
	for _, good := range []string{`{"allow-query": ["10.0.0.1/8", "key \"k\"", "10/8"]}`, `{"version": "a\"b"}`, `{"allow-transfer": []}`,
		`{"version": "` + strings.Repeat("a", 255) + `"}`} {
		if _, _, err := change(t, before, good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
}

func TestOptions(t *testing.T) {
	c := testConf(t)
	writeFile(t, c.Path, readFixture(t, "named.conf"))
	o, err := c.Options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"file":"` + c.Path + `","options":{"allow-query":["localhost","friends","!198.51.100.7","198.51.100.0/24"],"allow-recursion":null,` +
		`"allow-transfer":["key \"ns2\""],"hostname":null,"listen-on":{"port":53,"addresses":["127.0.0.1","192.0.2.1"]},` +
		`"listen-on-v6":{"port":null,"addresses":["any"]},"querylog":null,"rate-limit":null,"recursion":false,"server-id":null,"version":null},` +
		`"read_only":{},"warnings":[],"closed_by_default":["allow-transfer","hostname","version"]}`; jsonOf(t, o) != want {
		t.Errorf("got\n%s\nwant\n%s", jsonOf(t, o), want)
	}

	if err := os.Chmod(c.Path, 0o640); err != nil { // as on Fedora
		t.Fatal(err)
	}
	changes, err := c.SetOptions(t.Context(), parseValues(t, `{"allow-query": ["localhost", "!198.51.100.7", "198.51.100.0/24", "::1"],
		"allow-transfer": ["none"], "recursion": null, "version": "warn me"}`))
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "changes", changes, []string{"allow-query { localhost; !198.51.100.7; 198.51.100.0/24; ::1; }",
		"allow-transfer { none; }", "recursion removed", `version "warn me"`})
	want := strings.NewReplacer("\t\tfriends;         // see above\n", "", "\t\t198.51.100.0/24;\n", "\t\t198.51.100.0/24;\n\t\t::1;\n",
		`{ key "ns2"; }`, "{ none; }", "\trecursion no;\n", "", "// the default\n", "// the default\n\tversion \"warn me\";\n").Replace(readFixture(t, "named.conf"))
	if got := read(t, c.Path); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := mode(t, c.Path); got != 0o640 {
		t.Errorf("the mode of the file is %v", got)
	}
	wantBackups(t, c.StateDir, map[string]string{"named.conf": readFixture(t, "named.conf")})
	wantLines(t, "files", files(t, filepath.Dir(c.Path)), []string{"named.conf", "named.conf.bindhole", "state"})
	wantLines(t, "state", files(t, c.StateDir.Path), []string{"backups", "lock"})

	o, err = c.Options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Count(want[:strings.Index(want, "warn me")], "\n") + 1
	wantLines(t, "warnings", o.Warnings, []string{fmt.Sprintf("%s:%d: option 'warn me' is deprecated", c.Path, line)})

	// Nothing happens if nothing changes.
	changes, err = c.SetOptions(t.Context(), parseValues(t, `{"recursion": null, "allow-transfer": ["none"]}`))
	if changes != nil || err != nil || read(t, c.Path) != want {
		t.Errorf("got %q, %v", changes, err)
	}
	wantBackups(t, c.StateDir, map[string]string{"named.conf": readFixture(t, "named.conf")})
}

// Whatever goes wrong, the file stays as it is.
func TestSetOptionsFails(t *testing.T) {
	c := testConf(t)
	const before = "// x\noptions { recursion no; };\n"
	writeFile(t, c.Path, before)
	set := func(what string) error {
		t.Helper()
		_, err := c.SetOptions(t.Context(), parseValues(t, `{"version": "reject me"}`))
		if got := read(t, c.Path); !strings.HasPrefix(got, before) || strings.Contains(got, "reject me") {
			t.Errorf("%s: the file is\n%s", what, got)
		}
		wantLines(t, what+": files", files(t, filepath.Dir(c.Path)), []string{"named.conf", "named.conf.bindhole", "state"})
		return err
	}
	wantError(t, "rejected", set("rejected"), refusal.ConfigRejected,
		"named would not accept this configuration: "+c.Path+":2: unknown option 'reject me'.")
	wantBackups(t, c.StateDir, nil)

	c.Checkconf.Path = "/nonexistent/named-checkconf"
	if err := set("without named-checkconf"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without named-checkconf: got %v", err)
	}
	o, err := c.Options(t.Context())
	// Exemption: compares message text, as a warning is only a text for the web UI.
	if err != nil || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "/nonexistent/named-checkconf: no such file") {
		t.Errorf("without named-checkconf: got %v, %v", o, err)
	}
	if changes, err := c.SetOptions(t.Context(), parseValues(t, `{"recursion": false}`)); changes != nil || err != nil {
		t.Errorf("without a change, there is nothing to check: got %q, %v", changes, err)
	}

	c.Checkconf.Path = script(t, "echo '// by hand' >> '"+c.Path+"'").Path
	wantError(t, "a change by someone else", set("a change by someone else"), refusal.Busy,
		"Someone else has just changed "+c.Path)
}

// bindhole does not change a text that it cannot read, or that has no options.
func TestSetFailsOnBrokenText(t *testing.T) {
	recursion := option{name: "recursion", kind: boolKind{}}
	if _, err := recursion.set("options {\n", true); err == nil {
		t.Error("a brace without its counterpart: got no error")
	}
	if _, err := recursion.set("zone \"a.test\" { };\n", true); err == nil {
		t.Error("no options statement: got no error")
	}
}

// The options statement can be in any file, and can include files itself.
func TestOptionsInIncludes(t *testing.T) {
	c := testConf(t)
	dir := filepath.Dir(c.Path)
	path := func(name string) string { return filepath.Join(dir, name) }
	writeFile(t, c.Path, "include \""+path("a.conf")+"\";\ninclude \""+path("b.conf")+"\";\n")
	writeFile(t, path("a.conf"), "acl x { any; };\n")
	// The options of a zone are not those of the server.
	zone := "{ include \"" + path("zone.conf") + "\"; };\n"
	b := "zone \"x.test\" " + zone + "options {\n\trecursion no;\n\tinclude \"" + path("c.conf") + "\";\n\tinclude \"" + path("missing.conf") +
		"\";\n\tinclude \"*.conf\";\n};\nzone \"y.test\" " + zone
	writeFile(t, path("b.conf"), b)
	writeFile(t, path("c.conf"), "version \"C\";\ninclude \""+path("d.conf")+"\";\n")
	writeFile(t, path("d.conf"), "allow-query { any; };\nrecursion yes;\n")
	writeFile(t, path("zone.conf"), "allow-transfer { any; };\n")
	if err := os.Symlink("b.conf", path("link.conf")); err != nil {
		t.Fatal(err)
	}

	o, err := c.Options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if o.File != path("b.conf") {
		t.Errorf("the options are in %s", o.File)
	}
	// What is not set in sight might be set where bindhole cannot look.
	unseen := `include "` + path("missing.conf") + `"; include "*.conf";`
	want := map[string]string{
		"allow-query":     "allow-query { any; };",
		"recursion":       "recursion no; recursion yes;",
		"version":         `version "C";`,
		"allow-recursion": unseen, "allow-transfer": unseen, "listen-on": unseen, "listen-on-v6": unseen, "querylog": unseen, "rate-limit": unseen,
		"hostname": unseen, "server-id": unseen,
	}
	if !maps.Equal(o.ReadOnly, want) {
		t.Errorf("got %q, want %q", o.ReadOnly, want)
	}
	wantLines(t, "options", slices.Sorted(maps.Keys(o.Values)), nil)
	// Exemption: compares message text, as the warnings are only texts for the web UI.
	if len(o.Warnings) != 3 || !strings.Contains(o.Warnings[0], "/missing.conf: no such file") ||
		o.Warnings[1] != `bindhole does not follow include "*.conf" in `+path("b.conf")+", only a full path" ||
		!strings.HasSuffix(o.Warnings[2], path("b.conf")+":5: parsing failed: file not found.") {
		t.Errorf("the warnings are %q", o.Warnings)
	}

	// Without the missing file, changes are possible, also through a link.
	b = strings.Replace(b, "\tinclude \""+path("missing.conf")+"\";\n\tinclude \"*.conf\";\n", "", 1)
	writeFile(t, path("b.conf"), b)
	writeFile(t, c.Path, "include \""+path("link.conf")+"\";\n")
	if _, err = c.SetOptions(t.Context(), parseValues(t, `{"allow-transfer": ["none"]}`)); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, path("b.conf")), strings.Replace(b, "\n};", "\n\tallow-transfer { none; };\n};", 1); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if target, err := os.Readlink(path("link.conf")); target != "b.conf" || err != nil {
		t.Errorf("the link is gone: %q, %v", target, err)
	}
}

// An include that bindhole cannot follow can set an option, also if it is in a
// file that bindhole can read.
func TestOptionsWithUnseenInclude(t *testing.T) {
	c := testConf(t)
	inner := filepath.Join(filepath.Dir(c.Path), "inner.conf")
	writeFile(t, inner, "include \"rel.conf\";\n")
	writeFile(t, c.Path, "options { recursion no; include \""+inner+"\"; };\n")
	o, err := c.Options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// BIND takes only one recursion, so the one in sight is the one.
	if want := map[string]any{"recursion": false}; !maps.Equal(o.Values, want) {
		t.Errorf("got %v, want %v", o.Values, want)
	}
	_, err = c.SetOptions(t.Context(), parseValues(t, `{"version": "x"}`))
	wantError(t, "an option that is not in sight", err, refusal.OptionReadOnly, `include "rel.conf";`)
}

func TestNoOptions(t *testing.T) {
	c := testConf(t)
	check := func(message string) {
		t.Helper()
		_, err := c.Options(t.Context())
		wantError(t, "get", err, refusal.ConfigUnsupported, message)
		_, err = c.SetOptions(t.Context(), parseValues(t, `{"recursion": false}`))
		wantError(t, "set", err, refusal.ConfigUnsupported, message)
	}
	check("There is no options statement in " + c.Path + ".")

	// It might be in one of these files.
	broken := filepath.Join(filepath.Dir(c.Path), "broken.conf")
	writeFile(t, broken, "x;\noptions {")
	writeFile(t, c.Path, "include \"conf.d/x\"; include \""+broken+"\"; include \""+c.Path+"\"; include /etc/y; include;")
	check("There is no options statement in " + c.Path + ". But it might be in a part that bindhole has not seen: " +
		`bindhole does not follow include "conf.d/x" in ` + c.Path + ", only a full path; " +
		"bindhole cannot read " + broken + ": line 2: a brace without its counterpart; " + c.Path + " includes itself.")

	writeFile(t, c.Path, "options { recursion no }")
	check("bindhole cannot read " + c.Path + ": line 1: a statement without a semicolon.")

	if err := os.Remove(c.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Options(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without named.conf: got %v", err)
	}
	if _, err := c.SetOptions(t.Context(), nil); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without named.conf: got %v", err)
	}
}

// Whatever the editor does, a mistake must not get through.
func TestDiffersIn(t *testing.T) {
	const text = "acl x { any; }; options { recursion no; version none; };"
	c := &confFile{statements: mustParseConf(t, text)}
	values := map[string]any{"recursion": true}
	for next, want := range map[string]bool{
		"options{recursion yes;version none;};":                             false,
		"acl x {any;}; options{recursion yes;version none;};":               true,
		"acl x {any;}; options{version none;recursion yes;};":               true,
		"acl x {any;}; options{recursion no;version none;};":                false,
		"acl x {any;}; options{version none;};":                             false,
		"acl x {any;}; options{recursion yes;recursion yes;version none;};": false,
		"acl x {any;}; options{recursion yes;};":                            false,
		"acl x {any;}; options{recursion yes;version none;}; x;":            false,
		"acl x {none;}; options{recursion yes;version none;};":              false,
		"acl x {any;};": false,
		"acl x {any;}; options{recursion yes;version none;": false,
	} {
		if got := c.differsIn(next, values); got != want {
			t.Errorf("%s: got %v", next, got)
		}
	}
	if !c.differsIn(text, nil) {
		t.Error("the same text is not the same")
	}
}
