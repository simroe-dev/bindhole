package bind

import (
	"strings"
	"testing"

	"bindhole/engine/internal/refusal"
)

// What users can enter, and what the zone gets.
func TestInput(t *testing.T) {
	long := strings.Repeat("x", 63)
	half := strings.Repeat("0123456789abcdef", 2)
	full := strings.ToUpper(half + half)
	for _, tc := range []struct{ in, want string }{
		{"www A 192.0.2.1", "www A 192.0.2.1"},
		{"@ A 192.0.2.1", "@ A 192.0.2.1"},
		{"example.test. A 192.0.2.1", "@ A 192.0.2.1"},
		{"www.Example.TEST. A 192.0.2.1", "www A 192.0.2.1"},
		{"a.b.c A 192.0.2.1", "a.b.c A 192.0.2.1"},
		{"*.dev A 192.0.2.1", "*.dev A 192.0.2.1"},
		{"2/25 A 192.0.2.1", "2/25 A 192.0.2.1"}, // RFC 2317
		{"_dmarc TXT v=DMARC1;_p=none", "_dmarc TXT v=DMARC1; p=none"},
		{long + " A 192.0.2.1", long + " A 192.0.2.1"},
		{strings.Repeat("x.", 119) + "xx A 192.0.2.1", strings.Repeat("x.", 119) + "xx A 192.0.2.1"},
		{"www 0 A 192.0.2.1", "www 0 A 192.0.2.1"},
		{"www 2147483647 A 192.0.2.1", "www 2147483647 A 192.0.2.1"},
		{"www AAAA 2001:DB8:0::0:1", "www AAAA 2001:db8::1"},
		{"www AAAA ::ffff:192.0.2.1", "www AAAA ::ffff:192.0.2.1"},
		{"www CNAME web", "www CNAME web.example.test."},
		{"www CNAME @", "www CNAME example.test."},
		{"www CNAME web.example.net.", "www CNAME web.example.net."},
		{"@ MX 010 mail", "@ MX 10 mail.example.test."},
		{"@ MX 0 .", "@ MX 0 ."}, // no mail, RFC 7505
		{"sub NS ns.sub.example.test.", "sub NS ns.sub.example.test."},
		{"1 PTR host.example.net.", "1 PTR host.example.net."},
		{"_sip._tcp SRV 0 65535 5060 sip", "_sip._tcp SRV 0 65535 5060 sip.example.test."},
		{"@ CAA 128 issuewild ;", "@ CAA 128 issuewild ;"},
		{"sub DS 12345 13 2 " + half + half, "sub DS 12345 13 2 " + full},
		{"sub DS 12345 8 9 ab_cd", "sub DS 12345 8 9 ABCD"}, // a type without a known length
		{"www SSHFP 4 2 " + half + half, "www SSHFP 4 2 " + full},
		{"_443._tcp TLSA 3 1 1 " + half + "_" + half, "_443._tcp TLSA 3 1 1 " + full},
		{"_443._tcp TLSA 3 0 0 abcdef", "_443._tcp TLSA 3 0 0 ABCDEF"},
		{`@ HTTPS 1 . alpn="h2,h3" port=443`, "@ HTTPS 1 . alpn=h2,h3 port=443"},
		{"@ HTTPS 0 web", "@ HTTPS 0 web.example.test."},
		{"_dns SVCB 1 dns.example.net. key667= no-default-alpn alpn=h2",
			"_dns SVCB 1 dns.example.net. key667 no-default-alpn alpn=h2"},
		{`@ NAPTR 100 010 U E2U+sip !^.*$!sip:info@example.com! .`,
			"@ NAPTR 100 10 U E2U+sip !^.*$!sip:info@example.com! ."},
	} {
		z := mustParse(t, head)
		r, err := z.Add(rr(tc.in))
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
		} else if r.String() != tc.want {
			t.Errorf("%s: got %s, want %s", tc.in, r, tc.want)
		}
	}
}

func TestInputRejects(t *testing.T) {
	for _, tc := range []struct{ in, message string }{
		{"www.example.net. A 192.0.2.1", `Wrong name: "www.example.net." is not in this zone.`},
		{"badexample.test. A 192.0.2.1", `Wrong name: "badexample.test." is not in this zone.`},
		{"www.example.test A 192.0.2.1", "Wrong name: www.example.test needs a dot at the end, as it would mean www.example.test.example.test. without one."},
		{"example.test A 192.0.2.1", "Wrong name: example.test needs a dot at the end"},
		{". A 192.0.2.1", `Wrong name: "." is not a valid name.`},
		{"a..b A 192.0.2.1", `Wrong name: "a..b" is not a valid name.`},
		{"-a A 192.0.2.1", `"-a" is not a valid name`},
		{"a- A 192.0.2.1", `"a-" is not a valid name`},
		{"a.*.b A 192.0.2.1", `"a.*.b" is not a valid name`},
		{"a* A 192.0.2.1", `"a*" is not a valid name`},
		{"é A 192.0.2.1", `"é" is not a valid name`},
		{`a\.b A 192.0.2.1`, `"a\\.b" is not a valid name`},
		{`a" A 192.0.2.1`, `"a\"" is not a valid name`},
		{"$TTL A 192.0.2.1", `"$TTL" is not a valid name`},
		{";a A 192.0.2.1", `";a" is not a valid name`},
		{strings.Repeat("x", 64) + " A 192.0.2.1", "is not a valid name"},
		{strings.Repeat("x.", 120) + "x A 192.0.2.1", "is too long"},

		{"www 2147483648 A 192.0.2.1", "The TTL must not be more than 2147483647."},
		{"www SOA ns hostmaster 1 2 3 4 5", `bindhole cannot write records of the type "SOA", only A, AAAA, CAA, CNAME, DS, HTTPS, MX, NAPTR, NS, PTR, SRV, SSHFP, SVCB, TLSA, TXT.`},
		{"www HINFO PC none", `bindhole cannot write records of the type "HINFO", only A,`},

		{"www A", "The data of A records are: address."},
		{"www A 192.0.2.1 192.0.2.2", "The data of A records are: address."},
		{"www MX mail", "The data of MX records are: preference, mail server."},
		{"www TXT", "The data of TXT records are: text."},

		{"www A 192.0.2.256", `Wrong address: "192.0.2.256" is not an IPv4 address.`},
		{"www A 192.0.2", `"192.0.2" is not an IPv4 address`},
		{"www A 2001:db8::1", `"2001:db8::1" is not an IPv4 address`},
		{"www AAAA 192.0.2.1", `"192.0.2.1" is not an IPv6 address`},
		{"www AAAA fe80::1%eth0", `"fe80::1%eth0" is not an IPv6 address`},
		{"www MX 65536 mail", `Wrong preference: "65536" is not a number from 0 to 65535.`},
		{"www MX -1 mail", `"-1" is not a number from 0 to 65535`},
		{"www CAA 256 issue x", `Wrong flags: "256" is not a number from 0 to 255.`},
		{"www CAA 0 is-sue x", `Wrong tag: "is-sue" has something other than letters and digits.`},

		{"www CNAME 192.0.2.1", "Wrong target: 192.0.2.1 is an address, but this must be a name."},
		{"www MX 1 2001:db8::1", "Wrong mail server: 2001:db8::1 is an address, but this must be a name."},
		{"www CNAME web.example.net", "Wrong target: web.example.net needs a dot at the end, as it would mean web.example.net.example.test. without one."},
		{"www CNAME *.example.net.", `Wrong target: "*.example.net." is not a valid name.`},
		{"www CNAME a;b", `"a;b" is not a valid name`},
		{"www CNAME web;", `"web;" is not a valid name`},

		{"www DS 1 13 2", "The data of DS records are: key tag, algorithm, digest type, digest."},
		{"www SVCB 1", "The data of SVCB records are: priority, target, parameter."},
		{"www NAPTR 1 1 U x y", "The data of NAPTR records are: order, preference, flags, services, regexp, replacement."},
		{"www DS 1 13 2 abcd", "Wrong digest: with digest type 2, it has 64 hex digits, not 4."},
		{"www DS 1 13 4 abcd", "Wrong digest: with digest type 4, it has 96 hex digits, not 4."},
		{"www SSHFP 4 1 abcd", "Wrong fingerprint: with fingerprint type 1, it has 40 hex digits, not 4."},
		{"www TLSA 3 1 2 abcd", "Wrong certificate data: with matching type 2, it has 128 hex digits, not 4."},
		{"www TLSA 3 1 0 abc", `Wrong certificate data: "abc" is not an even number of hex digits.`},
		{"www SSHFP 4 2 ab:cd", `Wrong fingerprint: "ab:cd" is not an even number of hex digits.`},
		{"www HTTPS x .", `Wrong priority: "x" is not a number from 0 to 65535.`},
		{"www HTTPS 1 192.0.2.1", "Wrong target: 192.0.2.1 is an address, but this must be a name."},
		{"www HTTPS 1 . ALPN=h2", `Wrong parameter: "ALPN=h2" is not a parameter like port=443.`},
		{`www HTTPS 1 . alpn=a\,b`, "is not a parameter"},
		{"www HTTPS 1 . alpn=h2;", "is not a parameter"},
		{`www HTTPS 1 . alpn="h2`, "is not a parameter"},
	} {
		z := mustParse(t, head)
		_, err := z.Add(rr(tc.in))
		wantError(t, tc.in, err, refusal.InvalidRecord, tc.message)
	}

	for _, r := range []Record{
		{Type: "A", Data: []string{"192.0.2.1"}}, // no name
		{Name: "a\nb", Type: "A", Data: []string{"192.0.2.1"}},
		{Name: "a b", Type: "A", Data: []string{"192.0.2.1"}},
		{Name: "a", Type: "A B", Data: []string{"192.0.2.1"}},
		{Name: "a", Type: "", Data: []string{"192.0.2.1"}},
		{Name: "a", Type: "A", Data: []string{"192.0.2.1\nb A 192.0.2.2"}},
		{Name: "a", Type: "A", Data: []string{""}},
		{Name: "a", Type: "CNAME", Data: []string{""}},
		{Name: "a", Type: "CNAME", Data: []string{"b\n"}},
		{Name: "a", Type: "CNAME", Data: []string{"b c"}},
		{Name: "a", Type: "CAA", Data: []string{"0", "", "x"}},
		{Name: "a", Type: "CAA", Data: []string{"0", "issue", "x\x00"}},
		{Name: "a", Type: "TXT", Data: []string{"x\ny"}},
		{Name: "a", Type: "TXT", Data: []string{"x\r"}},
		{Name: "a", Type: "TXT", Data: []string{"\x7f"}},
		{Name: "a", Type: "TLSA", Data: []string{"3", "0", "0", ""}},
		{Name: "a", Type: "HTTPS", Data: []string{"1", ".", "alpn=h2 port=1"}},
		{Name: "a", Type: "HTTPS", Data: []string{"1", ".", "port=1\n@ A 192.0.2.1"}},
		{Name: "a", Type: "NAPTR", Data: []string{"1", "1", "U", "x\n", "", "."}},
		{Name: "a", Type: "NAPTR", Data: []string{"1", "1", strings.Repeat("x", 256), "", "", "."}},
	} {
		z := mustParse(t, head)
		_, err := z.Add(r)
		wantError(t, r.String(), err, refusal.InvalidRecord, "")
		if got := join(z.entries); got != head {
			t.Errorf("%q has changed the zone:\n%s", r, got)
		}
	}
}

func TestTextsSurvive(t *testing.T) {
	full := strings.Repeat("x", 255)
	for text, pieces := range map[string]int{
		"": 1, " ": 1, `"`: 1, `\`: 1, `\"`: 1, `\010`: 1, "a;b": 1, "(": 1, ")": 1, "$TTL": 1, "@": 1, "é€😀": 1, "'`$(id)": 1,
		full: 1, full + "x": 2, full + full: 2, strings.Repeat("é", 200): 2,
	} {
		z := mustParse(t, head)
		r, err := z.Add(Record{Name: "a", Type: "TXT", Data: []string{text}})
		if err != nil {
			t.Errorf("%q: %v", text, err)
		} else if got := strings.Join(r.Data, ""); got != text || len(r.Data) != pieces {
			t.Errorf("got %q, want %q in %d pieces", r.Data, text, pieces)
		}
		for _, piece := range r.Data {
			if len(piece) > 255 {
				t.Errorf("a string with %d bytes", len(piece))
			}
		}
	}
}

// The strings of a NAPTR record can be empty, and have what needs escapes.
func TestCharacterStringsSurvive(t *testing.T) {
	z := mustParse(t, head)
	data := []string{"1", "2", "", `a "b";`, `!^(.*)$!sip:\1!`, "."}
	r, err := z.Add(Record{Name: "a", Type: "NAPTR", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "the data", r.Data, data)
	want := head + "a\tIN\tNAPTR\t" + `1 2 "" "a \"b\";" "!^(.*)$!sip:\\1!" .` + "\n"
	if got := join(z.entries); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestQuote(t *testing.T) {
	if got, want := quote("a\n\x7f\"\\;é"), `"a\010\127\"\\;é"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, word := range []string{`\`, `x\`, `\1`, `\12`, `\256`, `\1x3`} {
		if got, err := unquote(word); err == nil {
			t.Errorf("%s was accepted as %q", word, got)
		}
	}
}

func TestNames(t *testing.T) {
	for _, tc := range []struct{ word, origin, full, short string }{
		{"www", "example.test.", "www.example.test.", "www"},
		{"www.example.test.", "Example.Test.", "www.example.test.", "www"},
		{"@", "example.test.", "example.test.", "@"},
		{"example.net.", "example.test.", "example.net.", "example.net."},
		{"badexample.test.", "example.test.", "badexample.test.", "badexample.test."},
		{"a.b", ".", "a.b.", "a.b"},
		{".", "example.test.", ".", "."},
		{"@", ".", ".", "@"},
		{`a\.b`, "b.", `a\.b.b.`, `a\.b`},
		{`a\.b.`, "b.", `a\.b.`, `a\.b.`}, // one label, so it is not in b.
		{`\097\.\065`, "x.", `a\.A.x.`, `a\.A`},
		{`a\032b\;`, "x.", `a\032b\;.x.`, `a\032b\;`},
		{"é", "x.", `\195\169.x.`, `\195\169`},
		{`a\"b\127`, "x.", `a\"b\127.x.`, `a\"b\127`},
	} {
		full, err := fullName(tc.word, tc.origin)
		if err != nil || full != tc.full {
			t.Errorf("fullName(%s, %s) = %s, %v, want %s", tc.word, tc.origin, full, err, tc.full)
		}
		if got := relative(tc.full, tc.origin); got != tc.short {
			t.Errorf("relative(%s, %s) = %s, want %s", tc.full, tc.origin, got, tc.short)
		}
	}
}

func TestParseSeconds(t *testing.T) {
	for word, want := range map[string]uint32{
		"0": 0, "007": 7, "4294967295": 4294967295, "1h": 3600, "1H30M": 5400, "1w2d3h4m5s": 788645, "1s1w": 604801, "0w": 0,
		"4294967295s": 4294967295,
	} {
		if got, err := parseSeconds(word); err != nil || got != want {
			t.Errorf("%s: got %d, %v, want %d", word, got, err, want)
		}
	}
	for _, word := range []string{"", "h", "1x", "1h30", "-1", "+1", "1.5h", "1 h", "4294967296", "4294967296s", "7102w", "1h "} {
		if got, err := parseSeconds(word); err == nil {
			t.Errorf("%q was accepted as %d", word, got)
		}
	}
}
