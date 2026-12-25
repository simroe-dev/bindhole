package namedconf

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/safefile"
)

// meaning returns what statements say, no matter how the file spells them. The
// order only counts in lists.
func meaning(list []statement, ordered bool) []string {
	texts := []string{}
	for _, st := range list {
		if st.keyword() == "include" { // BIND shows what is in the file instead
			continue
		}
		var b strings.Builder
		for _, p := range st.parts {
			if p.block != nil {
				fmt.Fprintf(&b, "%q ", meaning(p.block, st.keyword() != "options"))
			} else {
				fmt.Fprintf(&b, "%q ", strings.ToLower(p.value()))
			}
		}
		texts = append(texts, b.String())
	}
	if !ordered {
		slices.Sort(texts)
	}
	return texts
}

func mustParseConf(t *testing.T, text string) []statement {
	t.Helper()
	list, err := parseConf(text)
	if err != nil {
		t.Fatalf("%v in\n%s", err, text)
	}
	return list
}

// The dump is what BIND 9.18 and 9.20 read from the file:
//
//	named-checkconf -c -p odd.conf >odd.conf.dump
func TestReadsConfLikeBIND(t *testing.T) {
	want := meaning(mustParseConf(t, readFixture(t, "odd.conf.dump")), false)
	text := readFixture(t, "odd.conf")
	wantLines(t, "odd.conf", meaning(mustParseConf(t, text), false), want)
	wantLines(t, "odd.conf without a last line end", meaning(mustParseConf(t, strings.TrimSuffix(text, "\n")), false), want)
	if len(want) != 8 {
		t.Errorf("there are %d statements", len(want))
	}
}

func TestStatements(t *testing.T) {
	for text, want := range map[string][]string{
		"":                     nil,
		" // x":                nil,
		"# x\r\n\t/* ; */\r\n": nil,
		"a b;c;":               {"a b", "c"},
		"a{};":                 {"a { }"},
		"a { b;c { d; }; };":   {"a { b; c { d; }; }"},
		"acl x { ! 10.0.0.0 / 8; !{ key k; }; };": {"acl x { !10.0.0.0/8; !{ key k; }; }"},
		`a "b  ;" "\"" 'c d' \;`:                  {`a "b  ;" "\"" 'c d' \`},
		"a no#x\n;b no//x\n;":                     {"a no", "b no"},
		"a\xa0\v\f b;":                            {"a\xa0\v\f b"}, // these are no blanks for BIND
		"a // x\r b;\n;":                          {"a"},           // and this is no line end
	} {
		var got []string
		for _, st := range mustParseConf(t, text) {
			got = append(got, st.String())
		}
		wantLines(t, text, got, want)
	}
}

func TestParseConfRejects(t *testing.T) {
	for text, message := range map[string]string{
		"a;\n/* b;":            "line 2: a comment without its end",
		"a\n/* b;":             "line 2: a comment without its end",
		"a { b;\n# } */\n/*/ ": "line 3: a comment without its end",
		"a;\nb":                "line 2: a statement without a semicolon",
		"a { b;\nc };":         "line 2: a statement without a semicolon",
		"a { b; }":             "line 1: a statement without a semicolon",
		"a;\n;":                "line 2: a semicolon without a statement",
		"a { b;; };":           "line 1: a semicolon without a statement",
		"a {\n b { c; };\n":    "line 1: a brace without its counterpart",
		"a;\n}; b;":            "line 2: a brace without its counterpart",
		"\na \"b;\n":           "line 2: a quote without its counterpart",
		`a "b\"; `:             "line 1: a quote without its counterpart",
		`a "b\`:                "line 1: a quote without its counterpart",
		"plugin query x {\n{}": "line 1: a brace without its counterpart",
		`dyndb x {}\`:          "line 1: a statement without a semicolon",
		`dyndb x {\`:           "line 1: a brace without its counterpart",
		"a \"\n\n\x00\";":      "line 3: this is not a text file",
		"\x00a;":               "line 1: this is not a text file",
		// BIND reads 10.0.0.0, / and 8 here.
		"acl a { 10.0.0.0/**/8; };": "line 1: a comment without a blank before it",
		"a\n\"x\ny\" b/* c */;":     "line 3: a comment without a blank before it",
	} {
		_, err := parseConf(text)
		wantError(t, text, err, refusal.ConfigUnsupported, message)
	}
}

func TestValue(t *testing.T) {
	for word, want := range map[string]string{
		`abc`:     `abc`,
		`a\"c`:    `a\"c`,
		`""`:      ``,
		`"a;b"`:   `a;b`,
		`"a\"b"`:  `a"b`,
		`"a\\"`:   `a\\`,
		`"a\\\""`: `a\\"`,
		`"a\x"`:   `a\x`,
	} {
		if got := (part{text: word}).value(); got != want {
			t.Errorf("%s is %s, want %s", word, got, want)
		}
	}
}

// FuzzConf looks for files that crash the parser or the editor, or where an edit
// hits the wrong place.
func FuzzConf(f *testing.F) {
	f.Add(readFixture(f, "odd.conf"))
	f.Add(readFixture(f, "named.conf"))
	f.Add("options { listen-on port 5 { a; b; }; version \"x\"; };")
	f.Add("options\r\n{\r\n\trecursion no; # x\r\n\tallow-query { any;\r\n\t\tb; };\r\n};\r\n")
	f.Fuzz(func(t *testing.T, text string) {
		list, err := parseConf(text)
		if err != nil {
			return
		}
		rest := text
		for _, st := range slices.Backward(list) {
			alone := mustParseConf(t, text[st.start:st.end])
			if len(alone) != 1 || alone[0].String() != st.String() {
				t.Fatalf("%q is something else on its own", text[st.start:st.end])
			}
			rest = removeStatement(rest, st)
		}
		if left := mustParseConf(t, rest); len(left) != 0 {
			t.Fatalf("%q is left without the statements", rest)
		}

		c := &confFile{File: safefile.File{Text: text}, statements: list}
		block, ok := optionsBlock(list)
		if !ok {
			return
		}
		have := c.readOptions(block)
		for _, changes := range []string{
			`{"listen-on": {"port": 7, "addresses": ["b", "c", "a"]}, "recursion": true, "version": null}`,
			`{"listen-on": {"addresses": ["none"]}, "allow-query": ["b", "x", "any"], "version": "none"}`,
			`{"listen-on": null, "allow-query": null, "recursion": null, "version": "y"}`,
		} {
			values := parseValues(t, changes)
			for name := range values {
				if _, ok := have.ReadOnly[name]; ok {
					delete(values, name)
				}
			}
			if _, _, err := c.changeOptions(block, values, nil); err != nil {
				t.Fatalf("%v: %s", err, changes)
			}
		}
	})
}
