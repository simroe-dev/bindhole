package bind

import (
	"testing"
)

// Whatever a file has in it, the parser must not lose or change any of it.
func FuzzParseZone(f *testing.F) {
	for _, text := range []string{head, odd, noTTL, "", "\\", "@ SOA ( ; \"\n", "$TTL 1\r\n"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		z, err := parseZone("example.test.", text)
		if err != nil {
			return
		}
		if got := join(z.entries); got != text {
			t.Errorf("got %q for %q", got, text)
		}
	})
}

// An edit must change the zone as asked, or be refused, but not break the file.
func FuzzEditZone(f *testing.F) {
	for _, text := range []string{head, odd, noTTL} {
		f.Add(text, "www", "192.0.2.9")
	}
	f.Fuzz(func(t *testing.T, text, name, address string) {
		z, err := parseZone("example.test.", text)
		if err != nil {
			return
		}
		before := len(z.records)
		rec, err := z.Add(Record{Name: name, Type: "A", Data: []string{address}})
		if err != nil {
			return
		}
		again, err := parseZone("example.test.", join(z.entries))
		if err != nil || len(again.records) != before+1 {
			t.Fatalf("adding %v to %q gives %q, %v", rec, text, join(z.entries), err)
		}
	})
}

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
		c := &confFile{file: file{text: text}, statements: list}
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
