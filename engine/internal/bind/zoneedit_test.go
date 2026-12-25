package bind

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/refusal"
)

// rr makes a record from one line like "www 300 A 192.0.2.1". An underscore
// stands for a space in the data.
func rr(line string) Record {
	words := strings.Fields(line)
	r := Record{Name: words[0]}
	if ttl, err := parseSeconds(words[1]); err == nil {
		r.TTL = &ttl
		words = words[1:]
	}
	r.Type = words[1]
	for _, w := range words[2:] {
		r.Data = append(r.Data, strings.ReplaceAll(w, "_", " "))
	}
	return r
}

func idOf(t *testing.T, z *Zone, line string) string {
	t.Helper()
	records := z.Records("", "")
	i := slices.Index(lines(records), line)
	if i < 0 {
		t.Fatalf("there is no record %q in\n%s", line, join(z.entries))
	}
	return records[i].ID
}

func add(line string) func(*testing.T, *Zone) error {
	return func(t *testing.T, z *Zone) error {
		_, err := z.Add(rr(line))
		return err
	}
}

func replace(old, line string) func(*testing.T, *Zone) error {
	return func(t *testing.T, z *Zone) error {
		_, err := z.Replace(idOf(t, z, old), rr(line))
		return err
	}
}

func remove(line string) func(*testing.T, *Zone) error {
	return func(t *testing.T, z *Zone) error {
		_, err := z.Remove(idOf(t, z, line))
		return err
	}
}

func setSOA(defaultTTL uint32, change func(*SOA)) func(*testing.T, *Zone) error {
	return func(t *testing.T, z *Zone) error {
		soa := z.SOA()
		if change != nil {
			change(&soa)
		}
		return z.SetSOA(soa, defaultTTL)
	}
}

// An edit touches as little of the file as possible, and what it writes looks
// like the lines around it.
func TestEditKeepsLayout(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after string // without head
		edit          func(*testing.T, *Zone) error
	}{
		{"add to a zone with nothing else", "", "www\tIN\tA\t192.0.2.1\n", add("www A 192.0.2.1")},
		{"add a name after the last record",
			"www     A 192.0.2.1 ; old\n\n; the end\n",
			"www     A 192.0.2.1 ; old\nmail    A 192.0.2.2\n\n; the end\n",
			add("mail A 192.0.2.2")},
		{"add the same type after the last of its kind",
			"www A 192.0.2.1\nwww A 192.0.2.2\nwww TXT x\nmail A 192.0.2.3\n",
			"www A 192.0.2.1\nwww A 192.0.2.2\nwww A 192.0.2.9\nwww TXT x\nmail A 192.0.2.3\n",
			add("www A 192.0.2.9")},
		{"add another type after the last record of the name",
			"www\t\tA\t192.0.2.1\n\t\tTXT\tx\nmail\t\tA\t192.0.2.3\n",
			"www\t\tA\t192.0.2.1\n\t\tTXT\tx\n\t\tMX\t10 mail\nmail\t\tA\t192.0.2.3\n",
			add("www MX 10 mail.example.test.")},
		{"add a name after a record without a name",
			"www\tA\t192.0.2.1\n\tA\t192.0.2.2\n",
			"www\tA\t192.0.2.1\n\tA\t192.0.2.2\nmail\tA\t192.0.2.3\n",
			add("mail A 192.0.2.3")},
		{"add below the right $ORIGIN",
			"$ORIGIN sub.example.test.\na A 192.0.2.1\n$ORIGIN example.test.\nb A 192.0.2.2\n",
			"$ORIGIN sub.example.test.\na A 192.0.2.1\nc A 192.0.2.3\n$ORIGIN example.test.\nb A 192.0.2.2\n",
			add("c.sub A 192.0.2.3")},
		{"do not add between records of one name",
			"$ORIGIN sub.example.test.\na A 192.0.2.1\n$ORIGIN example.test.\n  A 192.0.2.2\n",
			"$ORIGIN sub.example.test.\na A 192.0.2.1\n$ORIGIN example.test.\n  A 192.0.2.2\nc.sub A 192.0.2.3\n",
			add("c.sub A 192.0.2.3")},
		{"add to a last line without an end",
			"www A 192.0.2.1 ; x",
			"www A 192.0.2.1 ; x\nmail A 192.0.2.2\n",
			add("mail A 192.0.2.2")},
		{"add with a TTL of its own",
			"www IN A 192.0.2.1\n",
			"www IN A 192.0.2.1\nmail 300 IN A 192.0.2.2\n",
			add("mail 300 A 192.0.2.2")},
		{"add below another $TTL",
			"$TTL 5m\nwww A 192.0.2.1\n",
			"$TTL 5m\nwww A 192.0.2.1\nmail 3600 A 192.0.2.2\n",
			add("mail A 192.0.2.2")},
		{"add after a record on several lines",
			"www IN ( ; x\n  A 192.0.2.1 ) ; y\n",
			"www IN ( ; x\n  A 192.0.2.1 ) ; y\nmail IN A 192.0.2.2\n",
			add("mail A 192.0.2.2")},
		{"add after a record with a TTL of its own",
			"www 300 A 192.0.2.1\n",
			"www 300 A 192.0.2.1\nmail A 192.0.2.2\n",
			add("mail A 192.0.2.2")},
		{"add takes the TTL of its group",
			"www 5m IN A 192.0.2.1\n",
			"www 5m IN A 192.0.2.1\nwww 300 IN A 192.0.2.2\n",
			add("www A 192.0.2.2")},
		{"add gives its TTL to the group, but not to other types",
			"www A 192.0.2.1 ; x\nwww 10 TXT x\nmail TXT x\nwww 20 A 192.0.2.2\n",
			"www 300 A 192.0.2.1 ; x\nwww 10 TXT x\nmail TXT x\nwww 300 A 192.0.2.2\nwww 300 A 192.0.2.3\n",
			add("www 300 A 192.0.2.3")},
		{"add gives its TTL to records that it could not write",
			"www A \\# 4 C0000201\n",
			"www 300 A \\# 4 C0000201\nwww 300 A 192.0.2.2\n",
			add("www 300 A 192.0.2.2")},
		{"add a long text",
			"", "a\tIN\tTXT\t\"" + strings.Repeat("x", 255) + "\" \"" + strings.Repeat("x", 45) + "\"\n",
			add("a TXT " + strings.Repeat("x", 300))},
		{"add a text with special characters",
			"", "a\tIN\tTXT\t\"a \\\"b\\\\c\\\" ; (é\" \"\"\n",
			func(t *testing.T, z *Zone) error {
				_, err := z.Add(Record{Name: "a", Type: "txt", Data: []string{`a "b\c" ; (é`, ""}})
				return err
			}},

		{"replace the data",
			"www   A   192.0.2.1   ; note\n",
			"www   A   192.0.2.100 ; note\n",
			replace("www A 192.0.2.1", "www A 192.0.2.100")},
		{"replace one word of several",
			"a ( SRV 0 ; priority\n 5 ; weight\n 5060 sip ) ; end\n",
			"a ( SRV 0 ; priority\n 7 ; weight\n 5060 sip ) ; end\n",
			replace("a SRV 0 5 5060 sip.example.test.", "a SRV 0 7 5060 sip.example.test.")},
		{"replace the type",
			"a\tA\t192.0.2.1 ; x\n",
			"a\tAAAA\t2001:db8::1 ; x\n",
			replace("a A 192.0.2.1", "a AAAA 2001:db8::1")},
		{"replace with more words than before",
			"a TXT ( \"x\" ; one\n \"y\" ) ; two\nb TXT z\n",
			"a TXT \"1\" \"2\" \"3\" ; one ; two\nb TXT z\n",
			replace("a TXT x y", "a TXT 1 2 3")},
		{"replace with fewer words and keep the comments between them",
			"dkim TXT ( \"v=DKIM1;\" ; the key type\n \"p=AAAA\" )         ; key of 2026\n",
			"dkim TXT \"v=DKIM1;p=CCCC\" ; the key type         ; key of 2026\n",
			replace("dkim TXT v=DKIM1; p=AAAA", "dkim TXT v=DKIM1;p=CCCC")},
		{"replace with more words and keep a comment between words that stay",
			"a ( ; name\n TXT x ; one\n y )\n",
			"a TXT \"1\" \"2\" \"3\" ; name ; one\n",
			replace("a TXT x y", "a TXT 1 2 3")},
		{"replace with more words and keep what is in the comments",
			"a TXT ( x ; (one\n y ; (two\n ) ; (three)\nb TXT z\n",
			"a TXT \"1\" \"2\" \"3\" ; (one ; (two\n ; (three)\nb TXT z\n",
			replace("a TXT x y", "a TXT 1 2 3")},
		{"replace keeps the spelling of what stays the same",
			"a 1h30m MX 010 Mail.Example.TEST. ; x\n",
			"a 1h30m MX 20 Mail.Example.TEST. ; x\n",
			replace("a 5400 MX 10 Mail.Example.TEST.", "a 5400 MX 20 Mail.Example.TEST.")},
		{"replace nothing", "a 1h A 192.0.2.1\n", "a 1h A 192.0.2.1\n",
			replace("a 3600 A 192.0.2.1", "a 3600 A 192.0.2.1")},
		{"set a TTL",
			"www     IN A 192.0.2.1\nmail\tIN A 192.0.2.2\n",
			"www 300 IN A 192.0.2.1\nmail\tIN A 192.0.2.2\n",
			replace("www A 192.0.2.1", "www 300 A 192.0.2.1")},
		{"set a TTL where there is too little room",
			"www    A 192.0.2.1\n",
			"www    300 A 192.0.2.1\n",
			replace("www A 192.0.2.1", "www 300 A 192.0.2.1")},
		{"set a TTL between tabs",
			"www\tIN\tA\t192.0.2.1\n",
			"www\t300\tIN\tA\t192.0.2.1\n",
			replace("www A 192.0.2.1", "www 300 A 192.0.2.1")},
		{"change a TTL for the whole group",
			"www 5m A 192.0.2.1\n    5m A 192.0.2.2\n    5m TXT x\n",
			"www 60 A 192.0.2.1\n    60 A 192.0.2.2\n    5m TXT x\n",
			replace("www 300 A 192.0.2.2", "www 60 A 192.0.2.2")},
		{"remove a TTL",
			"www 300 IN A 192.0.2.1 ; x\nmail IN 300 ( ; y\n) A 192.0.2.1\n",
			"www IN A 192.0.2.1 ; x\nmail IN 300 ( ; y\n) A 192.0.2.1\n",
			replace("www 300 A 192.0.2.1", "www A 192.0.2.1")},
		{"remove a TTL with a comment",
			"mail IN 300 ( ; y\n) A 192.0.2.1\n",
			"mail IN  ( ; y\n) A 192.0.2.1\n",
			replace("mail 300 A 192.0.2.1", "mail A 192.0.2.1")},
		{"go back to the default below another $TTL",
			"$TTL 5m\nwww A 192.0.2.1\n",
			"$TTL 5m\nwww 3600 A 192.0.2.1\n",
			replace("www 300 A 192.0.2.1", "www A 192.0.2.1")},
		{"rename the first record of a group",
			"www A 192.0.2.1\n    A 192.0.2.2\n",
			"web A 192.0.2.1\nwww A 192.0.2.2\n",
			replace("www A 192.0.2.1", "web A 192.0.2.1")},
		{"rename in the middle of a group",
			"www\tA 192.0.2.1\n\tA 192.0.2.2\n; note\n\tA 192.0.2.3\n",
			"www\tA 192.0.2.1\nweb\tA 192.0.2.2\n; note\nwww\tA 192.0.2.3\n",
			replace("www A 192.0.2.2", "web A 192.0.2.2")},
		{"rename below another $ORIGIN",
			"$ORIGIN sub.example.test.\na A 192.0.2.1\n  A 192.0.2.2\n",
			"$ORIGIN sub.example.test.\nb A 192.0.2.1\na A 192.0.2.2\n",
			replace("a.sub A 192.0.2.1", "b.sub A 192.0.2.1")},
		{"rename to a name outside of $ORIGIN",
			"$ORIGIN sub.example.test.\na MX 1 b\n",
			"$ORIGIN sub.example.test.\na.example.test. MX 1 @\n",
			replace("a.sub MX 1 b.sub.example.test.", "a MX 1 sub.example.test.")},
		{"rename into a group with another TTL",
			"a A 192.0.2.1\nb 60 A 192.0.2.2\n",
			"b A 192.0.2.1\nb A 192.0.2.2\n",
			replace("a A 192.0.2.1", "b A 192.0.2.1")},

		{"remove a record", "a A 192.0.2.1\nb A 192.0.2.2 ; x\nc A 192.0.2.3\n", "a A 192.0.2.1\nc A 192.0.2.3\n",
			remove("b A 192.0.2.2")},
		{"remove the first record of a group",
			"www     A 192.0.2.1\n; note\n        A 192.0.2.2\n",
			"; note\nwww     A 192.0.2.2\n",
			remove("www A 192.0.2.1")},
		{"remove the first record of a group before another $ORIGIN",
			"www A 192.0.2.1\n$ORIGIN example.net.\n A 192.0.2.2\n",
			"$ORIGIN example.net.\nwww.example.test. A 192.0.2.2\n",
			remove("www A 192.0.2.1")},
		{"remove from the middle of a group",
			"www A 192.0.2.1\n  A 192.0.2.2\n  A 192.0.2.3\n", "www A 192.0.2.1\n  A 192.0.2.3\n",
			remove("www A 192.0.2.2")},
		{"remove a record on several lines",
			"; before\na TXT ( x ; one\n\n  ; two\n  y )\n; after\n", "; before\n; after\n",
			remove("a TXT x y")},
		{"remove one of two equal records",
			"a A 192.0.2.1 ; one\na A 192.0.2.1 ; two\n", "a A 192.0.2.1 ; two\n",
			remove("a A 192.0.2.1")},
	} {
		for variant, convert := range map[string]func(string) string{
			"":               func(s string) string { return s },
			", from Windows": func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") },
		} {
			z := mustParse(t, convert(head+tc.before))
			if err := tc.edit(t, z); err != nil {
				t.Errorf("%s%s: %v", tc.name, variant, err)
				continue
			}
			if got, want := join(z.entries), convert(head+tc.after); got != want {
				t.Errorf("%s%s:\n--- got\n%s\n--- want\n%s", tc.name, variant, got, want)
			}
		}
	}
}

func TestSetSOA(t *testing.T) {
	const ns = " NS ns.example.net.\n"
	minimum := func(n uint32) func(*SOA) { return func(soa *SOA) { soa.Minimum = n } }
	for _, tc := range []struct {
		name          string
		before, after string
		edit          func(*testing.T, *Zone) error
	}{
		{"the values keep their comments",
			"$TTL 1h ; default\n@ SOA ns1 admin (\n  7          ; serial\n  1h 5 6\n  1h )       ; minimum\n" + ns,
			"$TTL 1h ; default\n@ SOA ns1 a.b (\n  2026121500 ; serial\n  1h 5 6\n  300 )       ; minimum\n" + ns,
			setSOA(3600, func(soa *SOA) { soa.RName, soa.Serial, soa.Minimum = "a.b.example.test.", 2026121500, 300 })},
		{"$TTL", "$TTL 1h ; default\n@ SOA . . 1 2 3 4 5\n" + ns, "$TTL 60 ; default\n@ SOA . . 1 2 3 4 5\n" + ns,
			setSOA(60, nil)},
		{"the longest TTL", "$TTL 1h\n@ SOA . . 1 2 3 4 5\n" + ns, "$TTL 2147483647\n@ SOA . . 1 2 3 4 5\n" + ns,
			setSOA(maxTTL, nil)},
		{"a mail address with a dot in front of the @",
			"$TTL 1h\n@ SOA . . 1 2 3 4 5\n" + ns, "$TTL 1h\n@ SOA . joe\\.doe.example.net. 1 2 3 4 5\n" + ns,
			setSOA(3600, func(soa *SOA) { soa.RName = `joe\.doe.example.net.` })},
		{"several $TTL, like in the files that named writes",
			"$TTL 3600\n@ SOA . . 1 2 3 4 5\n" + ns + "$TTL 300\na A 192.0.2.1\n$TTL 1h\nb A 192.0.2.2\n",
			"$TTL 60\n@ SOA . . 1 2 3 4 5\n" + ns + "$TTL 300\na A 192.0.2.1\n$TTL 60\nb A 192.0.2.2\n",
			setSOA(60, nil)},
		{"no $TTL", "; note\n\n@ SOA . . 1 2 3 4 5\n" + ns, "; note\n\n$TTL 60\n@ SOA . . 1 2 3 4 5\n" + ns,
			setSOA(60, nil)},
		{"no $TTL, and the last field is the new default",
			"@ SOA . . 1 2 3 4 5\n" + ns, "@ SOA . . 1 2 3 4 60\n" + ns, setSOA(60, minimum(60))},
		{"no $TTL, and the last field must not become the default",
			"@ SOA . . 1 2 3 4 5\n" + ns, "$TTL 5\n@ SOA . . 1 2 3 4 60\n" + ns, setSOA(5, minimum(60))},
		{"no $TTL, but a TTL of the SOA record",
			"@ 50 SOA . . 1 2 3 4 5\n" + ns, "@ 50 SOA . . 1 2 3 4 60\n" + ns, setSOA(50, minimum(60))},
		{"no $TTL, but a record with a TTL before the SOA record",
			"a 0 A 192.0.2.1\n@ SOA . . 1 2 3 4 5\n" + ns, "a 0 A 192.0.2.1\n@ SOA . . 1 2 3 4 60\n" + ns,
			setSOA(0, minimum(60))},
	} {
		z := mustParse(t, tc.before)
		if err := tc.edit(t, z); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		} else if got := join(z.entries); got != tc.after {
			t.Errorf("%s:\n--- got\n%s\n--- want\n%s", tc.name, got, tc.after)
		}
	}

	z := mustParse(t, head)
	wantError(t, "a long TTL", z.SetSOA(z.SOA(), 1<<31), refusal.InvalidZone, "The default TTL must not be more than 2147483647.")
	for change, message := range map[*SOA]string{
		{MName: "192.0.2.1", RName: "hostmaster"}:   "Wrong mname: 192.0.2.1 is an address, but this must be a name.",
		{MName: "ns", RName: "joe.doe@example.net"}: `Wrong rname: write joe\.doe.example.net. for joe.doe@example.net.`,
		{MName: "ns"}: "Wrong rname: the name is missing.",
	} {
		wantError(t, "a bad SOA", z.SetSOA(*change, 3600), refusal.InvalidZone, message)
	}
	if got := join(z.entries); got != head {
		t.Errorf("a failed change has an effect:\n%s", got)
	}
}

// A record can depend on the lines before it. If a change would alter another
// record that way, bindhole does not make it.
func TestEditRefusesSideEffects(t *testing.T) {
	const text = "@ 50 SOA ns hostmaster 1 2 3 4 5\n NS ns.example.net.\na 60 A 192.0.2.1\n TXT x\nb A 192.0.2.2\n"
	for name, edit := range map[string]func(*testing.T, *Zone) error{
		"the TTL of a is also that of b":    replace("a 60 A 192.0.2.1", "a 70 A 192.0.2.1"),
		"without the first one, it is 50":   remove("a 60 A 192.0.2.1"),
		"a new record would do the same":    add("a 80 MX 1 mail"),
		"a default TTL would change b, too": setSOA(70, nil),
	} {
		z := mustParse(t, text)
		wantError(t, name, edit(t, z), refusal.ZoneUnsupported, "the change would affect other records, too")
		if got := join(z.entries); got != text {
			t.Errorf("%s: the failed edit has an effect:\n%s", name, got)
		}
		wantLines(t, name, lines(z.Records("", "")),
			[]string{"@ NS ns.example.net.", "a 60 A 192.0.2.1", "a 60 TXT x", "b 60 A 192.0.2.2"})
	}
	// All else is possible.
	z := mustParse(t, text)
	for _, edit := range []func(*testing.T, *Zone) error{
		replace("a 60 A 192.0.2.1", "a 60 A 192.0.2.3"), remove("b 60 A 192.0.2.2"), add("c 9 A 192.0.2.4"),
	} {
		if err := edit(t, z); err != nil {
			t.Error(err)
		}
	}
}

// Without $TTL, a record without a TTL has the one of the record before it.
func TestEditWithoutDefaultTTL(t *testing.T) {
	z := mustParse(t, "a 9 A 192.0.2.1\n@ 50 SOA . . 1 2 3 4 5\n NS ns.example.net.\n")
	for _, edit := range []func(*testing.T, *Zone) error{
		add("a A 192.0.2.2"), add("b A 192.0.2.3"), add("c 60 A 192.0.2.4"), add("d A 192.0.2.5"),
		remove("a 9 A 192.0.2.1"),
	} {
		if err := edit(t, z); err != nil {
			t.Error(err)
		}
	}
	want := "a 9 A 192.0.2.2\n@ 50 SOA . . 1 2 3 4 5\n NS ns.example.net.\n" +
		"b A 192.0.2.3\nc 60 A 192.0.2.4\nd 50 A 192.0.2.5\n"
	if got := join(z.entries); got != want {
		t.Errorf("--- got\n%s\n--- want\n%s", got, want)
	}

	// But $TTL 0 is a default, too.
	z = mustParse(t, "$TTL 0\n@ SOA . . 1 2 3 4 5\n NS ns.example.net.\na 9 A 192.0.2.1\n")
	if err := add("b A 192.0.2.2")(t, z); err != nil || !strings.HasSuffix(join(z.entries), "\nb A 192.0.2.2\n") {
		t.Errorf("%v in\n%s", err, join(z.entries))
	}

	// The parser does not accept what would come out here.
	z = mustParse(t, "@ 50 SOA . . 1 2 3 4 5\n NS ns.example.net.\na 9 A 192.0.2.1\na 8 A 192.0.2.2\nb 50 A 192.0.2.3\n")
	wantError(t, "mixed TTLs", add("c A 192.0.2.4")(t, z), refusal.ZoneUnsupported, "Make it by hand.")
}

func TestEditReturnsTheRecord(t *testing.T) {
	z := mustParse(t, head+"www 300 A 192.0.2.1\n")
	added, err := z.Add(Record{Name: "WWW.example.test.", Type: "a", Data: []string{"192.0.2.2"}})
	if err != nil {
		t.Fatal(err)
	}
	if added.String() != "WWW 300 A 192.0.2.2" || added.ID != idOf(t, z, added.String()) {
		t.Errorf("Add returned %+v", added)
	}
	changed, err := z.Replace(added.ID, rr("mail 60 MX 1 mail"))
	if err != nil {
		t.Fatal(err)
	}
	if changed.String() != "mail 60 MX 1 mail.example.test." || changed.ID != idOf(t, z, changed.String()) {
		t.Errorf("Replace returned %+v", changed)
	}
	if _, err := z.Remove(added.ID); err == nil {
		t.Error("the old ID still works")
	}
	if _, err := z.Replace(changed.ID, rr("mail A 1")); err == nil {
		t.Error("Replace accepts a bad record")
	}
	if removed, err := z.Remove(changed.ID); err != nil || removed.ID != changed.ID {
		t.Errorf("Remove returned %+v, %v", removed, err)
	}
	wantLines(t, "in the end", lines(z.Records("", "")), []string{"@ NS ns.example.net.", "www 300 A 192.0.2.1"})
}

func TestEditRefusesDuplicates(t *testing.T) {
	const text = head + "a A 192.0.2.1\na A 192.0.2.2\nb MX 1 mail\n"
	for name, edit := range map[string]func(*testing.T, *Zone) error{
		"add":                  add("a A 192.0.2.1"),
		"add with another TTL": add("a 60 A 192.0.2.1"),
		"add in upper case":    add("B mx 1 MAIL.example.test."),
		"replace":              replace("a A 192.0.2.1", "a A 192.0.2.2"),
	} {
		wantError(t, name, edit(t, mustParse(t, text)), refusal.RecordExists, "The zone has this record already.")
	}
	// The same record with another TTL or spelling is no duplicate of itself.
	for _, line := range []string{"a 60 A 192.0.2.1", "A A 192.0.2.1"} {
		if err := replace("a A 192.0.2.1", line)(t, mustParse(t, text)); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

func TestEditUnknownRecord(t *testing.T) {
	z := mustParse(t, head)
	for _, id := range []string{"", "0", "0123456789abcdef-0", z.records[0].ID} { // the last one is the SOA record
		_, err := z.Remove(id)
		wantError(t, id, err, refusal.RecordNotFound, "There is no such record.")
		_, err = z.Replace(id, rr("a A 192.0.2.1"))
		wantError(t, id, err, refusal.RecordNotFound, "There is no such record.")
	}
}

// A record that bindhole would not write itself can keep its odd parts.
func TestReplaceAcceptsAShortDigest(t *testing.T) {
	z := mustParse(t, head+"www TLSA 3 1 1 abcd\n")
	old := z.Records("www", "")[0]
	old.TTL = new(uint32(60))
	changed, err := z.Replace(old.ID, old)
	if err != nil {
		t.Fatal(err)
	}
	changed.Data = []string{"2", "1", "1", "ABCD"}
	_, err = z.Replace(changed.ID, changed)
	wantError(t, "other data", err, refusal.InvalidRecord, "it has 64 hex digits")
}

// A record that bindhole would not write itself can keep its odd parts.
func TestReplaceAcceptsWhatIsThere(t *testing.T) {
	z := mustParse(t, head+`my\ host MX 10 -x-`+"\n")
	old := z.Records(`my\032host`, "")[0]
	if _, err := z.Add(old); err == nil {
		t.Error("the test does not test anything")
	}
	old.Data = []string{"20", old.Data[1]}
	if _, err := z.Replace(old.ID, old); err != nil {
		t.Error(err)
	}
	if got, want := join(z.entries), head+`my\ host MX 20 -x-`+"\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Exemption: compares message text, as the point is that Error gives the text for the user.
func TestErrorIsForTheUser(t *testing.T) {
	_, err := mustParse(t, head).Add(Record{Name: "www"})
	if refused, ok := errors.AsType[*refusal.Error](err); !ok || err.Error() != refused.Message {
		t.Errorf("got %v", err)
	}
}
