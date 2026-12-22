package bind

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// head is the start of most zones in these tests. It has three lines.
const head = `$TTL 1h
@	IN	SOA	ns hostmaster 1 4h 1h 2w 1h
	IN	NS	ns.example.net.
`

func readFixture(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func mustParse(t *testing.T, text string) *Zone {
	t.Helper()
	z, err := parseZone("example.test.", text)
	if err != nil {
		t.Fatalf("%v in\n%s", err, text)
	}
	return z
}

// wantError checks that bindhole refuses something for the right reason.
// Exemption: compares message text, as the web UI shows the message to the user.
func wantError(t *testing.T, what string, err error, key, message string) {
	t.Helper()
	refused, ok := errors.AsType[*Error](err)
	if !ok || refused.Key != key || !strings.Contains(refused.Message, message) {
		t.Errorf("%s:\ngot  %v\nwant %s: %s", what, err, key, message)
	}
}

// lines returns records the way the log shows them.
func lines(records []Record) []string {
	var list []string
	for _, r := range records {
		list = append(list, r.String())
	}
	return list
}

func wantLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\ngot  %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

// summary returns what the records of a zone mean, no matter how the file
// spells and orders them.
func summary(z *Zone) []string {
	var list []string
	for _, rec := range z.records {
		switch {
		case relative(rec.name, z.name) == rec.name: // BIND ignores it
		case rec.ReadOnly:
			list = append(list, fmt.Sprintf("%d %s %s", rec.ttl, strings.ToLower(rec.name), rec.Type))
		default:
			list = append(list, fmt.Sprintf("%d %s", rec.ttl, rec.content()))
		}
	}
	slices.Sort(list)
	return list
}

// The dumps are what BIND 9.18 and 9.20 read from these files, as one plain line
// per record. BIND itself also wrote two of the files, from hand.zone:
//
//	named-checkzone -i none -k ignore -D -s full -o hand.dump example.test hand.zone
//	named-checkzone -D -s relative -o named-9.18.zone example.test hand.zone
func TestReadsFilesLikeBIND(t *testing.T) {
	for file, dump := range map[string]string{
		"hand.zone":       "hand.dump",
		"named-9.18.zone": "hand.dump",
		"named-9.20.zone": "hand.dump",
		"odd.zone":        "odd.dump",
	} {
		want := summary(mustParse(t, readFixture(t, dump)))
		unix := readFixture(t, file)
		for variant, text := range map[string]string{
			"":                          unix,
			", without a last line end": strings.TrimSuffix(unix, "\n"),
			", from Windows":            strings.ReplaceAll(unix, "\n", "\r\n"),
		} {
			z := mustParse(t, text)
			if join(z.entries) != text {
				t.Errorf("%s%s: the entries do not give the text of the file", file, variant)
			}
			wantLines(t, file+variant, summary(z), want)
		}
	}
}

func TestRecords(t *testing.T) {
	z := mustParse(t, readFixture(t, "hand.zone"))
	for _, tc := range []struct {
		name, rrtype string
		want         []string
	}{
		{"www", "", []string{"www 300 A 192.0.2.3", "www 300 A 192.0.2.4", "www 300 AAAA 2001:db8::3"}},
		{"WWW.Example.Test.", "aaaa", []string{"www 300 AAAA 2001:db8::3"}},
		{"@", "MX", []string{"@ MX 10 mail.example.test.", "@ MX 20 mail.example.net."}},
		{"example.test.", "NS", []string{"@ NS ns1.example.test.", "@ NS ns2.example.net."}},
		{"router.branch", "", []string{"router.branch 86400 A 192.0.2.66"}},
		{"", "TXT", []string{"@ TXT v=spf1 mx -all",
			"key._domainkey TXT v=DKIM1; k=rsa;  p=MFwwDQYJKoZIhvcNAQEBBQADSwAwSAJBAKj34Gkx"}},
		{"printer", "HINFO", []string{`printer HINFO "LaserJet 4" none`}},
		// Its digest is in two pieces.
		{"_443._tcp.www", "",
			[]string{"_443._tcp.www TLSA 3 1 1 " + strings.Repeat("0123456789ABCDEF", 4)}},
		{"", "SOA", nil}, // it is not for this list
		{"ww", "", nil},
	} {
		got := z.Records(tc.name, tc.rrtype)
		wantLines(t, fmt.Sprintf("%q %q", tc.name, tc.rrtype), lines(got), tc.want)
		if got == nil {
			t.Error("the list is nil, which is null and not [] in JSON")
		}
		for _, r := range got {
			if r.ReadOnly != (r.Type == "HINFO") {
				t.Errorf("%s: ReadOnly is %v", r, r.ReadOnly)
			}
		}
	}
	if got, want := len(z.Records("", "")), 22; got != want {
		t.Errorf("the zone has %d records, want %d", got, want)
	}

	if got, want := z.SOA(), (SOA{"ns1.example.test.", "hostmaster.example.test.", 2026121400, 14400, 3600, 1209600, 3600}); got != want {
		t.Errorf("SOA:\ngot  %v\nwant %v", got, want)
	}
	if z.Name() != "example.test" || z.DefaultTTL() != 3600 {
		t.Errorf("got the zone %s with the TTL %d", z.Name(), z.DefaultTTL())
	}
}

// Which TTL a record has if the file does not say. This is what BIND 9.18 and
// 9.20 do.
func TestTTL(t *testing.T) {
	const ns = "  NS ns.example.net.\n"
	for _, tc := range []struct {
		text       string
		defaultTTL uint32
		want       []string
	}{
		// $TTL counts for what comes after it.
		{"$TTL 60\n@ SOA . . 1 2 3 4 5\n" + ns, 60, []string{"@ NS ns.example.net."}},
		{"$TTL 60\n@ 70 SOA . . 1 2 3 4 5\n" + ns, 60, []string{"@ NS ns.example.net."}},
		{"$TTL 60\n@ SOA . . 1 2 3 4 5\n" + ns + "$TTL 70\na A 192.0.2.1\nb 60 A 192.0.2.2\n", 60,
			[]string{"@ NS ns.example.net.", "a 70 A 192.0.2.1", "b 60 A 192.0.2.2"}},
		{"@ 50 SOA . . 1 2 3 4 5\n" + ns + "$TTL 1h30m\na A 192.0.2.1\n", 5400,
			[]string{"@ 50 NS ns.example.net.", "a A 192.0.2.1"}},
		{"$TTL 0\n@ SOA . . 1 2 3 4 5\n" + ns + "a 9 A 192.0.2.1\nb A 192.0.2.2\n$TTL 70\nc A 192.0.2.3\n", 0,
			[]string{"@ NS ns.example.net.", "a 9 A 192.0.2.1", "b A 192.0.2.2", "c 70 A 192.0.2.3"}},

		// Without $TTL, the last field of the SOA record is the default.
		{"@ SOA . . 1 2 3 4 5\n" + ns + "a 9 A 192.0.2.1\nb A 192.0.2.2\n", 5,
			[]string{"@ NS ns.example.net.", "a 9 A 192.0.2.1", "b A 192.0.2.2"}},
		// But if the SOA record has a TTL itself, each one counts until the next.
		{"@ 50 SOA . . 1 2 3 4 5\n" + ns + "a 9 A 192.0.2.1\nb A 192.0.2.2\n", 50,
			[]string{"@ NS ns.example.net.", "a 9 A 192.0.2.1", "b 9 A 192.0.2.2"}},
		{"a 9 A 192.0.2.1\n@ SOA . . 1 2 3 4 5\n" + ns + "b A 192.0.2.2\n", 9,
			[]string{"a 9 A 192.0.2.1", "@ NS ns.example.net.", "b A 192.0.2.2"}},
	} {
		z := mustParse(t, tc.text)
		wantLines(t, tc.text, lines(z.Records("", "")), tc.want)
		if z.DefaultTTL() != tc.defaultTTL {
			t.Errorf("%s\nthe default TTL is %d, want %d", tc.text, z.DefaultTTL(), tc.defaultTTL)
		}
	}

	// BIND serves both addresses with the TTL 9, and then c also gets 9 and not 8.
	// The parser does not try to keep track of that.
	mixed := "@ 50 SOA . . 1 2 3 4 5\n" + ns + "a 9 A 192.0.2.1\na 8 A 192.0.2.2\n"
	mustParse(t, mixed)
	mustParse(t, mixed+"c 7 A 192.0.2.3\n")
	mustParse(t, mixed+"$TTL 0\nc A 192.0.2.3\n")
	for text, message := range map[string]string{
		mixed + "c A 192.0.2.3\n":                                 "line 5: a record without a TTL, and no $TTL before it",
		"a 9 A 192.0.2.1\na 0 A 192.0.2.2\n@ SOA . . 1 2 3 4 5\n": "line 3: a record without a TTL, and no $TTL before it",
	} {
		_, err := parseZone("example.test.", text)
		wantError(t, text, err, ZoneUnsupported, message)
	}
}

func TestParseRejects(t *testing.T) {
	for _, tc := range []struct{ text, message string }{
		{"$INCLUDE other.zone", "line 4: $INCLUDE is not supported"},
		{"\n$generate 1-9 host$ A 192.0.2.$", "line 5: $GENERATE is not supported"},
		{"$DATE 20261215000000", "line 4: $DATE is not supported"},
		{"$TTL", "line 4: $TTL needs exactly one value"},
		{"$TTL 1h 2h", "line 4: $TTL needs exactly one value"},
		{`$ORIGIN "sub"`, "line 4: $ORIGIN needs exactly one value"},
		{"$ORIGIN a..b", "line 4: a..b has an empty label"},
		{"$TTL 1h30", `line 4: "1h30" is not a time`},
		{"$TTL 2147483648", "line 4: the TTL 2147483648 is too large"},

		{"www", "line 4: a record without a type"},
		{"www 1h IN", "line 4: a record without a type"},
		{`www "A" 192.0.2.1`, "line 4: a record without a type"},
		{`"www" A 192.0.2.1`, "line 4: a name in quotes"},
		{"www 1x A 192.0.2.1", `line 4: "1x" is not a time`},
		{"www 2147483648 A 192.0.2.1", "line 4: the TTL 2147483648 is too large"},
		{"www 99999w A 192.0.2.1", `line 4: "99999w" is too long a time`},
		{".www A 192.0.2.1", "line 4: .www has an empty label"},
		{`www\25 A 192.0.2.1`, `line 4: bad escape in \25`},
		{`www\256 A 192.0.2.1`, `line 4: bad escape in \256`},

		{"a TXT (\n\n\"x\"", "line 6: a parenthesis without its counterpart"},
		{"a TXT (\nx ) )\n", "line 5: a parenthesis without its counterpart"},
		{"(www A 192.0.2.1)", "line 4: a parenthesis at the start of the line"},
		{"a TXT \"x\nb TXT \"y\"", "line 4: a quote without its counterpart"},
		{`a TXT "x`, "line 4: a quote without its counterpart"},
		{"a TXT x\\\n", "line 4: a backslash at the end of the line"},
		{"a TXT \"x\\\n\"", "line 4: a backslash at the end of the line"},
		{"a TXT x\\", "line 4: a backslash at the end of the line"},
		{"a A 192.0.2.1\rb A 192.0.2.2", "line 4: a carriage return in the middle of the line"},
		{"; \x00", "line 4: this is not a text file"},

		{"@ SOA ns hostmaster 1 2 3 4 5", "line 4: a second SOA record"},
	} {
		_, err := parseZone("example.test.", head+tc.text)
		wantError(t, tc.text, err, ZoneUnsupported, tc.message)
	}

	for _, tc := range []struct{ text, message string }{
		{"", "there is no SOA record"},
		{"\x00", "line 1: this is not a text file"},
		{"\tA 192.0.2.1", "line 1: the first record has no name"},
		{"www A 192.0.2.1", "line 1: a record without a TTL, and no $TTL before it"},
		{"www 60 SOA ns hostmaster 1 2 3 4 5", "line 1: the SOA record is for www.example.test., but the zone is example.test."},
		{"@ 60 SOA ns hostmaster 1 2 3 4", "line 1: cannot read the SOA record"},
		{"@ 60 SOA ns hostmaster -1 2 3 4 5", "line 1: cannot read the SOA record"},
		// Seven words of generic syntax could pass for the fields of an SOA record.
		{`@ 60 SOA \# 22 0000000000 0100000002 0000000300 0000040000 0005`, "line 1: cannot read the SOA record"},
		{"@ SOA ns hostmaster 1 2 3 4 2147483648", "line 1: the TTL 2147483648 is too large"},
	} {
		_, err := parseZone("example.test.", tc.text)
		wantError(t, tc.text, err, ZoneUnsupported, tc.message)
	}
}

// bindhole shows these records, but could not write them back as they are.
func TestReadOnlyRecords(t *testing.T) {
	for text, want := range map[string]string{
		`www HINFO "PC" none`:        `www HINFO "PC" none`,
		`www HTTPS 1 . alpn="h2 h3"`: `www HTTPS 1 . alpn="h2 h3"`,
		`www HTTPS \# 3 000100`:      `www HTTPS \# 3 000100`,
		`www TXT \# 4 03616263`:      `www TXT \# 4 03616263`,
		`www TXT \# 4 0361 6263`:     `www TXT \# 4 0361 6263`,
		`www DS 1 RSASHA256 2 ABCD`:  `www DS 1 RSASHA256 2 ABCD`,
		`www A \# 4 C0000201`:        `www A \# 4 C0000201`,
		`www A 192.0.2.1 192.0.2.2`:  `www A 192.0.2.1 192.0.2.2`,
		`www A "192.0.2.1"`:          `www A "192.0.2.1"`,
		`www A`:                      `www A`,
		`www TXT`:                    `www TXT`,
		`www TXT "lat\233in"`:        `www TXT "lat\233in"`,
		`www TXT "\999"`:             `www TXT "\999"`,
		`www MX 10 a..b`:             `www MX 10 a..b`,
		`www MX 65536 mail`:          `www MX 65536 mail`,
		`www CAA 0 "issue" ";"`:      `www CAA 0 "issue" ";"`,
	} {
		z := mustParse(t, head+text)
		records := z.Records("www", "")
		wantLines(t, text, lines(records), []string{want})
		if len(records) != 1 {
			continue
		}
		if !records[0].ReadOnly {
			t.Errorf("%s: ReadOnly is false", text)
		}
		_, err := z.Remove(records[0].ID)
		wantError(t, text, err, RecordReadOnly, "bindhole cannot edit this "+records[0].Type+" record")
		_, err = z.Replace(records[0].ID, Record{Name: "www", Type: "A", Data: []string{"192.0.2.1"}})
		wantError(t, text, err, RecordReadOnly, "bindhole cannot edit this "+records[0].Type+" record")
	}
}

func TestRecordIDs(t *testing.T) {
	ids := func(text string) (list []string) {
		for _, rec := range mustParse(t, head+text).records {
			list = append(list, rec.ID)
		}
		return list[2:] // without the two in head
	}
	one := ids("www A 192.0.2.1")[0]
	for _, same := range []string{
		"a TXT x\nwww 3600 IN A 192.0.2.1 ; note",
		"a TXT x\nWWW.example.test. A 192.0.2.1",
		"www A 192.0.2.2\n A 192.0.2.1",
	} {
		if got := ids(same); got[1] != one {
			t.Errorf("%q has another ID", same)
		}
	}
	for _, other := range []string{"ww A 192.0.2.1", "www 60 A 192.0.2.1", "www A 192.0.2.2", "www TXT 192.0.2.1"} {
		if ids(other)[0] == one {
			t.Errorf("%q has the same ID", other)
		}
	}

	// A file can have the same record twice.
	if got := ids("www A 192.0.2.1\nmail A 192.0.2.1\nwww A 192.0.2.1"); got[0] != one || got[2] == one ||
		strings.TrimSuffix(got[0], "-0") != strings.TrimSuffix(got[2], "-1") {
		t.Errorf("got the IDs %q", got)
	}

	// The case of names does not matter, but that of texts does.
	if a, b := ids("a MX 1 mail"), ids("a MX 1 MAIL"); a[0] != b[0] {
		t.Error("the ID depends on the case of a name")
	}
	if a, b := ids("a TXT mail"), ids("a TXT MAIL"); a[0] == b[0] {
		t.Error("the ID does not depend on the case of a text")
	}
}

// FuzzZone looks for files that crash the parser or the editor, or come out
// different than they went in.
func FuzzZone(f *testing.F) {
	for _, name := range []string{"hand.zone", "named-9.18.zone", "odd.zone"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(string(data))
	}
	f.Fuzz(func(t *testing.T, text string) {
		z, err := parseZone("example.test.", text)
		if err != nil {
			return
		}
		if join(z.entries) != text {
			t.Fatal("the entries do not give the text of the file")
		}
		for _, r := range z.Records("", "") {
			z, _ := parseZone("example.test.", text)
			z.Replace(r.ID, Record{Name: "new", Type: "MX", Data: []string{"1", "mail"}})
			z.Replace(r.ID, r)
			z.Remove(r.ID)
			z.Add(Record{Name: r.Name, TTL: new(uint32(7)), Type: "TXT", Data: []string{"x", "y"}})
		}
		z.SetSOA(SOA{MName: "ns"}, 5)

		z, _ = parseZone("example.test.", text) // it parsed above
		z.Apply(fuzzBatch(z.Records("", "")))
	})
}

// fuzzBatch deletes and changes records, and upserts another type at the name of
// the first one.
func fuzzBatch(records []Record) []Change {
	name := "new"
	if len(records) > 0 {
		name = records[0].Name
	}
	changes := []Change{{Action: "upsert", Records: []Record{
		{Name: name, Type: "TXT", Data: []string{"x"}},
		{Name: name, Type: "TXT", Data: []string{"y"}},
	}}}
	for i, r := range records {
		if r.ReadOnly || r.Type == "TXT" {
			continue
		}
		switch i % 3 {
		case 0:
			changes = append(changes, Change{Action: "delete", ID: r.ID})
		case 1:
			moved := Record{Name: "moved", Type: r.Type, Data: r.Data}
			changes = append(changes, Change{Action: "replace", ID: r.ID, Record: &moved})
		case 2:
			copied := Record{Name: "copy", Type: r.Type, Data: r.Data}
			changes = append(changes, Change{Action: "create", Record: &copied})
		}
	}
	return changes
}
