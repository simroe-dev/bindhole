package bind

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withOptions writes a configuration with these lines in the options block.
func withOptions(t *testing.T, c *NamedConf, lines string) {
	t.Helper()
	writeFile(t, c.Path, "include \""+c.ZoneConf+"\";\noptions {\n\trecursion no;\n"+lines+"};\n")
}

func contents(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func closedRecord(t *testing.T, c *NamedConf) []string {
	t.Helper()
	var names []string
	text := contents(t, filepath.Join(c.StateDir.Dir, "defaults.json"))
	if err := json.Unmarshal([]byte(text), &names); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
	return names
}

func applyDefaults(t *testing.T, c *NamedConf) (changes, skipped []string) {
	t.Helper()
	changes, skipped, err := c.ApplyDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return changes, skipped
}

func TestApplyDefaults(t *testing.T) {
	c := testConf(t)
	withOptions(t, c, "")

	changes, skipped := applyDefaults(t, c)
	want := []string{"allow-transfer { none; }", "version none", "hostname none"}
	if !slices.Equal(changes, want) || len(skipped) != 0 {
		t.Errorf("got %q, skipped %q, want %q", changes, skipped, want)
	}
	text := contents(t, c.Path)
	for _, line := range []string{"allow-transfer { none; };", "version none;", "hostname none;"} {
		if !strings.Contains(text, line) {
			t.Errorf("there is no %s in\n%s", line, text)
		}
	}
	names := []string{"allow-transfer", "hostname", "version"}
	if got := closedRecord(t, c); !slices.Equal(got, names) {
		t.Errorf("recorded %q, want %q", got, names)
	}

	// The next start changes nothing, and still knows what it closed.
	if changes, _ := applyDefaults(t, c); changes != nil || contents(t, c.Path) != text {
		t.Errorf("a second call changes %q", changes)
	}
	if got := closedRecord(t, c); !slices.Equal(got, names) {
		t.Errorf("then recorded %q, want %q", got, names)
	}
}

func TestApplyDefaultsKeepsSetValues(t *testing.T) {
	c := testConf(t)
	set := "\tversion \"y\";\n\tallow-transfer { 10.0.0.1; };\n"
	withOptions(t, c, set)

	changes, _ := applyDefaults(t, c)
	if want := []string{"hostname none"}; !slices.Equal(changes, want) {
		t.Errorf("got %q, want %q", changes, want)
	}
	if text := contents(t, c.Path); !strings.Contains(text, set) {
		t.Errorf("the set values changed:\n%s", text)
	}
	if got := closedRecord(t, c); !slices.Equal(got, []string{"hostname"}) {
		t.Errorf("recorded %q", got)
	}
}

func TestApplyDefaultsInsecureOpensWhatWasClosed(t *testing.T) {
	c := testConf(t)
	withOptions(t, c, "")
	applyDefaults(t, c)
	// The admin sets a version afterwards, which stays.
	writeFile(t, c.Path, strings.Replace(contents(t, c.Path), "version none;", `version "y";`, 1))

	c.Insecure = true
	applyDefaults(t, c)
	text := contents(t, c.Path)
	for _, gone := range []string{"allow-transfer", "hostname"} {
		if strings.Contains(text, gone+" ") {
			t.Errorf("%s is still set:\n%s", gone, text)
		}
	}
	if !strings.Contains(text, `version "y";`) {
		t.Errorf("the version of the admin is gone:\n%s", text)
	}
	if got := closedRecord(t, c); len(got) != 0 {
		t.Errorf("recorded %q, want nothing", got)
	}
}

func TestApplyDefaultsInsecureFromTheStart(t *testing.T) {
	c := testConf(t)
	c.Insecure = true
	withOptions(t, c, "\thostname none;\n")
	before := contents(t, c.Path)

	if changes, _ := applyDefaults(t, c); changes != nil || contents(t, c.Path) != before {
		t.Errorf("changed %q", changes)
	}
	_, err := os.Stat(filepath.Join(c.StateDir.Dir, "defaults.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("there is a record: %v", err)
	}
}

func TestApplyDefaultsSkipsWhatItCannotEdit(t *testing.T) {
	c := testConf(t)
	withOptions(t, c, "\tversion x;\n")

	_, skipped := applyDefaults(t, c)
	if !slices.Equal(skipped, []string{"version"}) {
		t.Errorf("skipped %q", skipped)
	}
}

func TestApplyDefaultsWithoutOptions(t *testing.T) {
	c := testConf(t)
	if _, _, err := c.ApplyDefaults(t.Context()); err == nil {
		t.Error("there is no options statement, but no error")
	}
}

// A null closes what is closed by default, unless BIND's defaults are wanted.
func TestSetOptionsNull(t *testing.T) {
	for insecure, want := range map[bool]string{
		false: "\tversion none;\n",
		true:  "\trecursion no;\n};",
	} {
		c := testConf(t)
		c.Insecure = insecure
		withOptions(t, c, "\tversion \"y\";\n")

		if _, err := c.SetOptions(t.Context(), parseValues(t, `{"version": null}`)); err != nil {
			t.Fatal(err)
		}
		if text := contents(t, c.Path); !strings.Contains(text, want) {
			t.Errorf("insecure %t: there is no %q in\n%s", insecure, want, text)
		}
	}
}

func TestKeywordOptions(t *testing.T) {
	for _, tc := range []struct{ option, value, line string }{
		{option: "server-id", value: "hostname", line: "server-id hostname;"},
		{option: "server-id", value: "NONE", line: "server-id none;"},
		{option: "server-id", value: "ns1", line: `server-id "ns1";`},
		{option: "hostname", value: "none", line: "hostname none;"},
		{option: "hostname", value: "hostname", line: `hostname "hostname";`},
	} {
		c := testConf(t)
		c.Insecure = true
		withOptions(t, c, "")

		values := parseValues(t, `{"`+tc.option+`": "`+tc.value+`"}`)
		if _, err := c.SetOptions(t.Context(), values); err != nil {
			t.Fatal(err)
		}
		if text := contents(t, c.Path); !strings.Contains(text, tc.line) {
			t.Errorf("%s %s: there is no %s in\n%s", tc.option, tc.value, tc.line, text)
		}
	}
}

func TestReadKeywords(t *testing.T) {
	for line, want := range map[string]any{
		"server-id hostname;":   "hostname",
		`server-id "hostname";`: `"hostname"`, // a name, which the quotes keep apart
		`server-id "ns1";`:      "ns1",
		"server-id x;":          nil, // read-only
	} {
		c := &confFile{statements: mustParseConf(t, "options { "+line+" };")}
		block, _ := optionsBlock(c.statements)
		if got := c.readOptions(block).Values["server-id"]; got != want {
			t.Errorf("%s: got %#v, want %#v", line, got, want)
		}
	}
}
