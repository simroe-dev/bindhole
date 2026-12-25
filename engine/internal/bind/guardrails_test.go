package bind

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/refusal"
)

// guardedZone is lockedZone with more records, added past the guardrails.
func guardedZone(t *testing.T, s *Zones, lines ...string) {
	t.Helper()
	lockedZone(t, s)
	for _, line := range lines {
		if _, err := s.Confirmed().add(t, "example.test", line); err != nil {
			t.Fatal(err)
		}
	}
}

// drop removes all records of each "name TYPE", in one change.
func drop(t *testing.T, s *Zones, sets ...string) error {
	t.Helper()
	_, err := s.Update(t.Context(), "example.test", func(z *Zone) error {
		var changes []Change
		for _, set := range sets {
			name, rrtype, _ := strings.Cut(set, " ")
			for _, r := range z.Records(name, rrtype) {
				changes = append(changes, Change{Action: "delete", ID: r.ID})
			}
		}
		_, err := z.Apply(changes)
		return err
	})
	return err
}

func TestGuardrailHiddenRecords(t *testing.T) {
	setup := []string{"app.sub A 192.0.2.2", "child NS ns.child.example.test.", "ns.child A 192.0.2.3"}
	for _, tc := range []struct{ line, hidden string }{
		{"x.child A 192.0.2.4", "x.child A"},
		{"*.child A 192.0.2.4", "*.child A"},
		{"child TXT hello", "child TXT"},
		{"sub NS ns.example.net.", "app.sub A"},
		{"other NS ns.example.net.", ""},
		{"child DS 1 13 2 " + strings.Repeat("ab", 32), ""},
		{"ns.child AAAA 2001:db8::3", ""}, // glue
		{"www2 A 192.0.2.4", ""},
	} {
		s := testZones(t)
		guardedZone(t, s, setup...)
		_, err := s.add(t, "example.test", tc.line)
		if tc.hidden == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.line, err)
			}
			continue
		}
		wantError(t, tc.line, err, refusal.Guardrail, "would hide these records from clients: "+tc.hidden+".")
		if _, err := s.Confirmed().add(t, "example.test", tc.line); err != nil {
			t.Errorf("confirmed %s: %v", tc.line, err)
		}
	}
}

func TestGuardrailDanglingCNAME(t *testing.T) {
	setup := []string{
		"web A 192.0.2.5", "web A 192.0.2.6", "alias CNAME web", "ext CNAME www.example.net.",
		"deep.x A 192.0.2.7", "to-deep CNAME deep.x.example.test.",
		"w.z A 192.0.2.8", "*.z A 192.0.2.9", "to-wild CNAME w.z.example.test.",
	}
	for _, tc := range []struct {
		sets    []string
		dangles string
	}{
		{[]string{"web A"}, "alias CNAME web."},
		{[]string{"deep.x A"}, "to-deep CNAME deep.x."},
		{[]string{"w.z A"}, ""}, // the wildcard answers
		{[]string{"ext CNAME"}, ""},
		{[]string{"alias CNAME", "web A"}, ""},
	} {
		s := testZones(t)
		guardedZone(t, s, setup...)
		err := drop(t, s, tc.sets...)
		if tc.dangles == "" {
			if err != nil {
				t.Errorf("%v: %v", tc.sets, err)
			}
			continue
		}
		wantError(t, strings.Join(tc.sets, ", "), err, refusal.Guardrail, "point at nothing: "+tc.dangles)
	}
}

func TestGuardrailAllowsSmallerSetsAndNewTargets(t *testing.T) {
	s := testZones(t)
	guardedZone(t, s, "web A 192.0.2.5", "web A 192.0.2.6", "alias CNAME web")
	z, err := s.Get("example.test")
	if err != nil {
		t.Fatal(err)
	}
	id := z.Records("web", "A")[0].ID
	_, err = s.Update(t.Context(), "example.test", func(z *Zone) error {
		_, err := z.Remove(id)
		return err
	})
	if err != nil {
		t.Errorf("one of two addresses: %v", err)
	}
	if _, err := s.add(t, "example.test", "new CNAME nowhere"); err != nil {
		t.Errorf("a CNAME to a name that never was: %v", err)
	}
}

type logged struct {
	client, name, rrtype string
	age                  time.Duration
}

// askedZone has a query log with the queries, and a zone with an address at www.
func askedZone(t *testing.T, s *Zones, env map[string]string, queries ...logged) {
	t.Helper()
	var out strings.Builder
	for _, q := range queries {
		message := fmt.Sprintf("client @0x7f %s#5353 (%s): query: %s IN %s +E(0)K (192.0.2.53)",
			q.client, q.name, q.name, q.rrtype)
		micros := strconv.FormatInt(s.time().Add(-q.age).UnixMicro(), 10)
		line, err := json.Marshal(map[string]string{"MESSAGE": message, "__REALTIME_TIMESTAMP": micros})
		if err != nil {
			t.Fatal(err)
		}
		out.Write(append(line, '\n'))
	}
	path := filepath.Join(t.TempDir(), "journal.json")
	if err := os.WriteFile(path, []byte(out.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	env["STDOUT"] = path
	journal, _ := fakeJournal(t, env)
	lockedZone(t, s)
	s.Journal = &journal
}

func TestGuardrailStillQueried(t *testing.T) {
	www := func(client, rrtype string, age time.Duration) logged {
		return logged{client, "WWW.example.test", rrtype, age}
	}
	for name, tc := range map[string]struct {
		query   logged
		refused string
	}{
		"recent":     {www("192.0.2.7", "A", 5*time.Minute), "www A (192.0.2.7, 5 minutes ago)."},
		"any":        {www("2001:db8::7", "ANY", 0), "www A (2001:db8::7, just now)."},
		"old":        {www("192.0.2.7", "A", 21*time.Minute), ""}, // 15 minutes and the TTL of 300
		"other type": {www("192.0.2.7", "AAAA", 0), ""},
		"from here":  {www("127.0.0.1", "A", 0), ""},
		"other name": {logged{"192.0.2.7", "www.example.net", "A", 0}, ""},
	} {
		s := testZones(t)
		askedZone(t, s, map[string]string{}, tc.query)
		err := drop(t, s, "www A")
		if tc.refused == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		wantError(t, name, err, refusal.Guardrail, "Clients still ask for what would go: "+tc.refused)
	}
}

func TestGuardrailQueriedZone(t *testing.T) {
	s := testZones(t)
	askedZone(t, s, map[string]string{}, logged{"192.0.2.7", "www.example.test", "A", time.Minute})
	_, err := s.Delete(t.Context(), "example.test")
	wantError(t, "delete", err, refusal.Guardrail, "www A (192.0.2.7, 1 minute ago)")
	if _, err := s.Confirmed().Delete(t.Context(), "example.test"); err != nil {
		t.Errorf("confirmed delete: %v", err)
	}
}

// A check that did not run is no pass: the user has to say that the change is meant.
func TestGuardrailUnreadableLog(t *testing.T) {
	s := testZones(t)
	askedZone(t, s, map[string]string{"EXIT": "2"})
	wantError(t, "without the log", drop(t, s, "www A"), refusal.Guardrail, "cannot read the query log")
	if err := drop(t, s.Confirmed(), "www A"); err != nil {
		t.Errorf("confirmed: %v", err)
	}
}

// Queries that do not count, such as those of the server itself, can fill all lines that are
// read.
func TestGuardrailFullQueryLog(t *testing.T) {
	s := testZones(t)
	own := logged{"127.0.0.1", "www.example.test", "A", time.Second}
	askedZone(t, s, map[string]string{}, slices.Repeat([]logged{own}, maxLogMatches)...)
	wantError(t, "a full log", drop(t, s, "www A"), refusal.Guardrail, "more lines than bindhole reads")
}

// journalctl takes each search as one argument, and its regular expressions have limits, so
// many names are searched for in pieces.
func TestQueryPatternsOfManyNames(t *testing.T) {
	z, err := newZone("example.test.", testSOA, 3600, testRecords)
	if err != nil {
		t.Fatal(err)
	}
	check := queryCheck{names: indexOf(z)}
	var sets []removedSet
	for i := range 5000 {
		name := fmt.Sprintf("host%d.example.test.", i)
		sets = append(sets, removedSet{name: name, rrtype: "A"})
	}
	patterns := check.patterns(sets)
	if len(patterns) < 2 {
		t.Fatalf("%d patterns", len(patterns))
	}
	found := 0
	for _, pattern := range patterns {
		if len(pattern) > maxPattern+len("query: () ") {
			t.Errorf("a pattern has %d bytes", len(pattern))
		}
		found += strings.Count(pattern, " IN (A|ANY)")
	}
	if found != len(sets) {
		t.Errorf("the patterns have %d of %d sets", found, len(sets))
	}
}

// The pattern for journalctl and concerns have to agree on which queries a set answers.
func TestQueryCheckCutsAndWildcards(t *testing.T) {
	s := testZones(t)
	guardedZone(t, s, "child NS ns.example.net.", "*.w A 192.0.2.4", "x.w A 192.0.2.5",
		"alias CNAME www")
	z, err := s.Get("example.test")
	if err != nil {
		t.Fatal(err)
	}
	check := queryCheck{names: indexOf(z)}
	set := func(name, rrtype string) removedSet {
		return removedSet{name: name + ".example.test.", rrtype: rrtype}
	}
	for _, tc := range []struct {
		set          removedSet
		name, rrtype string
		concerns     bool
	}{
		{set("child", "NS"), "a.b.child.example.test", "A", true},
		{set("child", "NS"), "child.example.test", "MX", true},
		{set("child", "NS"), "notchild.example.test", "NS", false},
		{set("*.w", "A"), "any.w.example.test", "A", true},
		{set("*.w", "A"), "x.w.example.test", "A", false}, // it has records of its own
		{set("alias", "CNAME"), "Alias.example.test", "TXT", true},
	} {
		q := querylog.Query{Name: tc.name, Type: tc.rrtype}
		if got := check.concerns(tc.set, q); got != tc.concerns {
			t.Errorf("%v concerns %v: %v", q, tc.set, got)
		}
		pattern := regexp.MustCompile("(?i)query: (" + check.pattern(tc.set) + ") ")
		line := "query: " + tc.name + " IN " + tc.rrtype + " +E(0)"
		if tc.concerns && !pattern.MatchString(line) {
			t.Errorf("%s does not match %q", pattern, line)
		}
	}
}

// Problems are what the rules find in the zone as it is, however it came to be.
func TestZoneProblems(t *testing.T) {
	z, err := parseZone("example.test.", "$TTL 300\n@ SOA ns. admin 1 1h 1h 1w 1h\n"+
		"@ NS ns.example.net.\nsub NS ns.sub\nns.sub A 192.0.2.1\n"+
		"sub DS 1 13 2 "+strings.Repeat("ab", 32)+"\n"+
		"old.deep.sub A 192.0.2.2\ndeep.sub NS ns.example.net.\n"+
		"web A 192.0.2.3\nalias CNAME web\ngone CNAME missing\n"+
		"wild CNAME x.w\n*.w A 192.0.2.4\next CNAME www.example.net.\n")
	if err != nil {
		t.Fatal(err)
	}
	problems := z.Problems()
	got := map[string]string{}
	for _, r := range z.Records("", "") {
		if problem := problems[r.ID]; problem != "" {
			got[r.Name+" "+r.Type] = problem
		}
	}
	const hidden = "Hidden: sub is delegated, so named refers clients to other name servers instead."
	want := map[string]string{
		"old.deep.sub A": hidden,
		"deep.sub NS":    hidden,
		"gone CNAME":     "Points at nothing: the zone has no records for missing.",
	}
	if !maps.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestGuardrailNewZones(t *testing.T) {
	s := testZones(t)
	// A delegation with its glue, which may be in the zone.
	records := func(zone string, more ...Record) []Record {
		return append([]Record{rr("@ NS ns.example.net."), rr("sub NS ns.sub." + zone + "."),
			rr("ns.sub A 192.0.2.1")}, more...)
	}
	hidden := records("new.test", rr("a.sub A 192.0.2.2"))
	_, err := s.Create(t.Context(), "new.test", testSOA, 3600, hidden)
	wantError(t, "create", err, refusal.Guardrail, "would hide these records from clients: a.sub A.")
	if _, err := s.Create(t.Context(), "glue.test", testSOA, 3600, records("glue.test")); err != nil {
		t.Errorf("with glue only: %v", err)
	}
	file := "$TTL 1h\n@ SOA ns.example.net. admin 1 1h 1h 1w 1h\n@ NS ns.example.net.\n" +
		"sub NS ns.example.net.\nsub TXT hidden\n"
	_, err = s.Import(t.Context(), "import.test", file)
	wantError(t, "import", err, refusal.Guardrail, "sub TXT")
	if _, err := s.Confirmed().Import(t.Context(), "import.test", file); err != nil {
		t.Errorf("confirmed import: %v", err)
	}
}
