package bind

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"bindhole/engine/internal/refusal"
)

const importFile = `; secret comment
$ORIGIN example.test.
$TTL 1h
@	IN	SOA	ns1 hostmaster (
		2026121607 ; serial
		2h         ; refresh
		30m        ; retry
		1w         ; expire
		5m         ; minimum
		)
@ NS ns1
ns1 A 192.0.2.1
www 300 A 192.0.2.2
  300 A 192.0.2.3
@ MX 10 mail.example.net.
@ TXT "v=spf1 -all"
note TXT "a; b" "c"
alias CNAME www
$ORIGIN sub.example.test.
host A 192.0.2.4
`

// importBase is a zone of another server, to add records to.
const importBase = `$ORIGIN example.test.
$TTL 1h
@	IN	SOA	ns1 hostmaster 2026121607 2h 30m 1w 5m
@	IN	NS	ns.example.net.
`

func TestImport(t *testing.T) {
	s := testZones(t)
	z, err := s.Import(t.Context(), "Example.Test.", importFile)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "records", lines(z.Records("", "")), []string{
		"@ NS ns1.example.test.",
		"ns1 A 192.0.2.1",
		"www 300 A 192.0.2.2",
		"www 300 A 192.0.2.3",
		"@ MX 10 mail.example.net.",
		"@ TXT v=spf1 -all",
		"note TXT a; b c",
		"alias CNAME www.example.test.",
		"host.sub A 192.0.2.4",
	})
	want := SOA{
		MName: "ns1.example.test.", RName: "hostmaster.example.test.",
		Serial: 2026121608, Refresh: 7200, Retry: 1800, Expire: 604800, Minimum: 300,
	}
	if got := z.SOA(); got != want || z.DefaultTTL() != 3600 {
		t.Errorf("the SOA is %+v, the default TTL %d", got, z.DefaultTTL())
	}
	text := read(t, s.File("example.test"))
	const head = "; Zone file of example.test. Created by bindhole."
	if !strings.HasPrefix(text, head) || strings.Contains(text, "secret") {
		t.Errorf("the file is\n%s", text)
	}
	if got := read(t, s.Conf.ZoneConf); !strings.Contains(got, `zone "example.test"`) {
		t.Errorf("the statements are\n%s", got)
	}
}

func TestImportRefuses(t *testing.T) {
	const (
		noNS  = "$TTL 1h\n@ SOA ns1 hostmaster 1 2h 30m 1w 5m\nwww A 192.0.2.1\n"
		noSOA = "$TTL 1h\n@ NS ns.example.net.\n"
	)
	add := func(lines string) string { return importBase + lines + "\n" }
	for _, tc := range []struct{ what, text, message string }{
		{"$INCLUDE", add("$INCLUDE /etc/passwd"), "$INCLUDE is not supported"},
		{"$include", add("$include /etc/passwd"), "$INCLUDE is not supported"},
		{"$GENERATE", add("$GENERATE 1-9 h$ A 192.0.2.$"), "$GENERATE is not supported"},
		{"LOC", add("www LOC 52 N 4 E 0m"), "cannot write this LOC record"},
		{"raw data", add(`www A \# 4 C0000201`), "cannot write this A record"},
		{"a wrong address", add("www A 999.0.0.1"), "cannot write this A record"},
		{"another zone", add("www.other.test. A 192.0.2.1"), "Wrong name"},
		{"no final dot", add("www.example.test A 192.0.2.1"), "needs a dot at the end"},
		{"two TTLs", add("www 300 A 192.0.2.1\nwww 600 A 192.0.2.2"), "the TTLs 300 and 600"},
		{"no NS record", noNS, "needs an NS record"},
		{"no SOA record", noSOA, "there is no SOA record"},
		{"another SOA", "other.test. 60 SOA a. b. 1 2 3 4 5\n", "the SOA record is for"},
	} {
		s := testZones(t)
		_, err := s.Import(t.Context(), "example.test", tc.text)
		wantError(t, tc.what, err, refusal.InvalidZone, tc.message)
		wantLines(t, tc.what+": files", files(t, s.Dir), nil)
		if got, err := os.ReadFile(s.Conf.ZoneConf); err == nil && strings.Contains(string(got), "zone") {
			t.Errorf("%s: the statements are\n%s", tc.what, got)
		}
	}
}

// ownDirectives fails for a directive that bindhole does not write.
func ownDirectives(t *testing.T, z *Zone) {
	t.Helper()
	for _, e := range z.entries {
		if word := e.words[0].text; strings.HasPrefix(word, "$") && word != "$TTL" {
			t.Errorf("the file has the line %q", word)
		}
	}
}

// A line that only looks like a part of a record to bindhole must not reach BIND
// as a directive.
func TestImportNeverIncludes(t *testing.T) {
	s := testZones(t)
	text := importBase + "a TXT ( x\") y\"\n$INCLUDE /etc/shadow\nz )\n"
	z, err := s.Import(t.Context(), "example.test", text)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "text", lines(z.Records("a", "TXT")), []string{"a TXT x ) y $INCLUDE /etc/shadow z"})
	ownDirectives(t, z)
}

func TestImportDropsDoubles(t *testing.T) {
	s := testZones(t)
	z, err := s.Import(t.Context(), "example.test", importBase+"www A 192.0.2.1\nwww A 192.0.2.1\n")
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "records", lines(z.Records("www", "A")), []string{"www A 192.0.2.1"})
}

func TestImportManyRecords(t *testing.T) {
	var text strings.Builder
	text.WriteString(importBase)
	for i := range 5000 {
		fmt.Fprintf(&text, "h%d A 10.0.%d.%d\n", i, i/256, i%256)
	}
	s := testZones(t)
	z, err := s.Import(t.Context(), "example.test", text.String())
	if err != nil {
		t.Fatal(err)
	}
	if got := len(z.Records("", "")); got != 5001 {
		t.Errorf("got %d records", got)
	}
}

func TestExport(t *testing.T) {
	s := testZones(t)
	if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err != nil {
		t.Fatal(err)
	}
	zone, text, err := s.Export("EXAMPLE.test.")
	if err != nil {
		t.Fatal(err)
	}
	if want := read(t, s.File("example.test")); zone != "example.test" || text != want {
		t.Errorf("got the zone %q with\n%s\nwant\n%s", zone, text, want)
	}
	_, _, err = s.Export("other.test")
	wantError(t, "export", err, refusal.ZoneNotFound, "There is no zone")
}

func FuzzRebuild(f *testing.F) {
	f.Add(importFile)
	f.Add(importBase)
	f.Fuzz(func(t *testing.T, text string) {
		source, err := parseZone("example.test.", text)
		if err != nil {
			return
		}
		if z, err := rebuild(source); err == nil {
			ownDirectives(t, z)
		}
	})
}
