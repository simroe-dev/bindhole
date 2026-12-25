package namedconf

import (
	"testing"

	"bindhole/engine/internal/safefile"
)

// The same for named.conf.
func FuzzParseConf(f *testing.F) {
	for _, text := range []string{
		"options { recursion no; };\n", "options{version\"x\"/* y */;};", "zone \"a\" { type primary; };",
		"include \"/x\"; # c\n// d\n", "}", "options { rate-limit { log-only yes; }; };",
	} {
		f.Add(text)
	}
	recursion := option{"recursion", boolKind{}}
	f.Fuzz(func(t *testing.T, text string) {
		list, err := parseConf(text)
		if err != nil {
			return
		}
		block, ok := optionsBlock(list)
		if !ok {
			return
		}
		c := &confFile{File: safefile.File{Text: text}, statements: list}
		if _, editable := c.readOptions(block).Values["recursion"]; !editable {
			return
		}
		next, err := recursion.set(text, true)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		// What cannot be edited is refused, not written.
		if c.differsIn(next, map[string]any{"recursion": true}) {
			if _, err := parseConf(next); err != nil {
				t.Errorf("%q became %q: %v", text, next, err)
			}
		}
	})
}
