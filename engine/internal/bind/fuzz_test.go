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

// Replacing all records of a zone at once must give exactly the new ones, or be refused.
func FuzzReplaceSets(f *testing.F) {
	for _, text := range []string{head, odd, noTTL, switching} {
		f.Add(text, "www", "192.0.2.9")
	}
	f.Fuzz(func(t *testing.T, text, name, address string) {
		z, err := parseZone("example.test.", text)
		if err != nil {
			return
		}
		have := groupRecords(z.Records("", ""))
		want := groupRecords([]Record{{Name: name, Type: "A", Data: []string{address}}})
		if z.replaceSets(differingSets(have, want), want) != nil {
			return
		}
		if got := z.Records("", ""); len(got) != 1 {
			t.Fatalf("%q gives %v", text, got)
		}
	})
}
