package namedconf

import (
	"slices"
	"strings"
	"testing"
)

const pinned = "allow-recursion { localnets; localhost; }"

func TestOpenBy(t *testing.T) {
	for options, want := range map[string]string{
		"":                                     "", // BIND's default: only its own networks
		"recursion yes;":                       "",
		"allow-query { any; };":                "allow-query",
		"allow-query { ANY; }; recursion yes;": "allow-query",
		`allow-query { "any"; };`:              "allow-query",
		"allow-query { 0.0.0.0/0; };":          "allow-query",
		"allow-query { ::/0; };":               "allow-query",
		"allow-query { !192.0.2.1; any; };":    "allow-query",
		"allow-query { { friends; any; }; };":  "allow-query",
		"allow-query { any; }; recursion no;":  "",
		"allow-query { any; }; recursion 0;":   "",
		"allow-query { };":                     "",
		"allow-query { friends; 10/8; };":      "",
		"allow-query { none; any; };":          "", // the first element that fits decides
		"allow-query { !any; any; };":          "",
		"allow-query { !0.0.0.0/0; };":         "",
		// BIND takes only the first of these that is set.
		"allow-query { any; }; allow-recursion { 10/8; };":                                "",
		"allow-query { any; }; allow-query-cache { 10/8; };":                              "",
		"allow-query { 10/8; }; allow-query-cache { any; };":                              "allow-query-cache",
		"allow-recursion { any; }; allow-query-cache { 10/8; }; allow-query { 10/8; };":   "allow-recursion",
		"allow-recursion { 10/8; }; allow-query-cache { any; }; allow-query { any; };":    "",
		"allow-query { any; }; view x { recursion no; allow-recursion { localhost; }; };": "allow-query",
	} {
		if got := openBy(mustParseConf(t, options)); got != want {
			t.Errorf("%s: got %q, want %q", options, got, want)
		}
	}
}

// What makes BIND look up names for everyone comes with a list of those for whom it does.
func TestSetOptionsLimitsRecursion(t *testing.T) {
	for _, tc := range []struct{ name, lines, values, want string }{
		{"queries open up", "\trecursion yes;\n", `{"allow-query": ["any"]}`, pinned},
		{"recursion is not set", "", `{"allow-query": ["any"]}`, pinned},
		{"recursion comes back", "\tallow-query { any; };\n\trecursion no;\n", `{"recursion": true}`, pinned},
		{"recursion is no longer set", "\tallow-query { any; };\n\trecursion no;\n", `{"recursion": null}`, pinned},
		{"it was open before", "\tallow-query { any; };\n", `{"version": "x"}`, pinned},
		{"its list goes", "\tallow-query { any; };\n\tallow-recursion { 10.0.0.1; };\n",
			`{"allow-recursion": null}`, pinned},
		{"a list of the admin", "\tallow-query { any; };\n", `{"allow-recursion": ["10.0.0.1"]}`,
			"allow-recursion { 10.0.0.1; }"},
		{"for everyone, if the admin says so", "", `{"allow-query": ["any"], "allow-recursion": ["any"]}`,
			"allow-recursion { any; }"},
		{"queries of some", "\trecursion yes;\n", `{"allow-query": ["10.0.0.0/8"]}`, ""},
		{"no recursion", "\trecursion yes;\n", `{"allow-query": ["any"], "recursion": false}`, ""},
		{"the cache has a list", "\tallow-query-cache { 10.0.0.1; };\n", `{"allow-query": ["any"]}`, ""},
		{"its list goes, but queries are of some", "\tallow-recursion { 10.0.0.1; };\n",
			`{"allow-recursion": null}`, ""},
	} {
		c := testConf(t)
		writeFile(t, c.Path, "options {\n"+tc.lines+"};\n")
		if _, err := c.SetOptions(t.Context(), parseValues(t, tc.values)); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		text := contents(t, c.Path)
		if got := strings.Count(text, "allow-recursion"); got != min(len(tc.want), 1) || !strings.Contains(text, tc.want) {
			t.Errorf("%s: there is no single %q in\n%s", tc.name, tc.want, text)
		}
	}
}

// With insecure_defaults, only the warning is left.
func TestSetOptionsInsecureLeavesRecursion(t *testing.T) {
	c := testConf(t)
	c.Insecure = true
	writeFile(t, c.Path, "options {\n\tallow-recursion { 10.0.0.1; };\n};\n")
	values := parseValues(t, `{"allow-query": ["any"], "allow-recursion": null}`)
	if _, err := c.SetOptions(t.Context(), values); err != nil {
		t.Fatal(err)
	}
	if text := contents(t, c.Path); strings.Contains(text, "allow-recursion") {
		t.Errorf("there is a list for recursion:\n%s", text)
	}
	o, err := c.Options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(o.Warnings, openWarning) {
		t.Errorf("the warnings are %q", o.Warnings)
	}
}

// Leaving the field empty is no change where bindhole has filled it in.
func TestLimitedRecursionStays(t *testing.T) {
	c := testConf(t)
	before := "options {\n\t" + pinned + "; // ours\n\tallow-query { any; };\n};\n"
	writeFile(t, c.Path, before)
	changes, err := c.SetOptions(t.Context(), parseValues(t, `{"allow-recursion": null}`))
	if changes != nil || err != nil || contents(t, c.Path) != before {
		t.Errorf("got %q, %v, and the file is\n%s", changes, err, contents(t, c.Path))
	}
}

// This closes servers that an older bindhole has opened.
func TestApplyDefaultsLimitsRecursion(t *testing.T) {
	c := testConf(t)
	writeFile(t, c.Path, "options {\n\trecursion yes;\n\tallow-query { any; };\n};\n")
	changes, skipped := applyDefaults(t, c)
	if !slices.Contains(changes, pinned) || len(skipped) != 0 {
		t.Errorf("got %q, skipped %q", changes, skipped)
	}
	// To take it back would open recursion again, so bindhole leaves that to the admin.
	if got := closedRecord(t, c); slices.Contains(got, "allow-recursion") {
		t.Errorf("recorded %q", got)
	}
	c.Insecure = true
	applyDefaults(t, c)
	if text := contents(t, c.Path); !strings.Contains(text, pinned+";") {
		t.Errorf("recursion is open again:\n%s", text)
	}
}

func TestApplyDefaultsLeavesLimitedRecursion(t *testing.T) {
	for _, lines := range []string{
		"recursion yes; allow-query { localhost; };", // as on Fedora
		"allow-query { any; }; allow-recursion { any; };",
	} {
		c := testConf(t)
		writeFile(t, c.Path, "options { "+lines+" };\n")
		applyDefaults(t, c)
		if text := contents(t, c.Path); strings.Contains(text, "localnets") {
			t.Errorf("%s: this became\n%s", lines, text)
		}
	}
}

// An include that bindhole cannot follow might limit recursion, so it only says so.
func TestApplyDefaultsCannotLimitRecursion(t *testing.T) {
	c := testConf(t)
	writeFile(t, c.Path, "options { allow-query { any; }; version none; include \"x\"; };\n")
	changes, skipped := applyDefaults(t, c)
	if changes != nil || !slices.Contains(skipped, "allow-recursion") {
		t.Errorf("got %q, skipped %q", changes, skipped)
	}
}

func TestOpenResolverWarning(t *testing.T) {
	c := testConf(t)
	for lines, want := range map[string]bool{
		"allow-query { any; };":                           true,
		"allow-query { any; }; allow-recursion { any; };": true,
		"allow-query { any; }; " + pinned + ";":           false,
		"allow-query { any; }; recursion no;":             false,
	} {
		writeFile(t, c.Path, "options { "+lines+" };\n")
		o, err := c.Options(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(o.Warnings, openWarning); got != want {
			t.Errorf("%s: the warnings are %q", lines, o.Warnings)
		}
	}
}
