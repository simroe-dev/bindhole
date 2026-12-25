package querylog

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeJournal returns a Journal that runs testdata/fake-journalctl.sh, and a
// function that returns the arguments of the last call.
func fakeJournal(t *testing.T, env map[string]string) (Journal, func() []string) {
	t.Helper()
	path, err := filepath.Abs("../bind/testdata/fake-journalctl.sh")
	if err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKE_JOURNAL_ARGS", args)
	for key, value := range env {
		t.Setenv("FAKE_JOURNAL_"+key, value)
	}
	return Journal{Path: path, Unit: "named"}, func() []string {
		data, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
}

func journalArgs(lines, pattern string) []string {
	return []string{"--unit", "named", "--quiet", "--no-pager", "--case-sensitive=false",
		"--output", "json", "--output-fields", "MESSAGE", "--since", "-24h", "--reverse", "--lines", lines,
		"--grep", pattern}
}

func TestQueries(t *testing.T) {
	// The file is real output of journalctl with the BIND of Debian 12.
	journal, args := fakeJournal(t, map[string]string{"STDOUT": "../bind/testdata/journal.json"})
	got, err := journal.Queries(t.Context(), "", 4)
	if err != nil {
		t.Fatal(err)
	}
	at := func(micros int64) time.Time { return time.UnixMicro(micros).UTC() }
	want := []Query{
		{at(1797977226857021), "127.0.0.1", "7.8.9.10.in-addr.arpa", "PTR", "-E(0)K"},
		{at(1797977226831569), "127.0.0.2", "lab.test", "NS", "-"},
		{at(1797977231934424), "127.0.0.2", "lab.test", "NS", "-"},
		{at(1797977231914946), "127.0.0.1", `new\010line.lab.test`, "A", "-E(0)K"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if a, w := args(), journalArgs("4", "query: "); !slices.Equal(a, w) {
		t.Errorf("journalctl ran with %q, want %q", a, w)
	}
}

func TestQueriesOfZone(t *testing.T) {
	journal, args := fakeJournal(t, nil)
	if _, err := journal.Queries(t.Context(), "lab.test", 5); err != nil {
		t.Fatal(err)
	}
	a := args()
	pattern := a[len(a)-1]
	if w := journalArgs("5", `query: (\S+\.)?lab\.test `); !slices.Equal(a, w) {
		t.Errorf("journalctl ran with %q, want %q", a, w)
	}
	// journalctl is told to ignore case.
	match := regexp.MustCompile("(?i)" + pattern)
	for name, in := range map[string]bool{
		"lab.test": true, "www.lab.test": true, "a.b.LAB.Test": true,
		"mylab.test": false, "lab.test.example": false, "labxtest": false,
	} {
		line := "(" + name + "): query: " + name + " IN A +E(0) (192.0.2.53)"
		if match.MatchString(line) != in {
			t.Errorf("%q matches: %v", name, !in)
		}
	}
}

func TestQueriesFails(t *testing.T) {
	// journalctl exits with 1 and says nothing if no line matches.
	journal, _ := fakeJournal(t, map[string]string{"EXIT": "1"})
	got, err := journal.Queries(t.Context(), "", 1)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("no match: %v, %v", got, err)
	}
	for _, tc := range []struct{ exit, stderr, want string }{
		{"1", "../bind/testdata/journal-error.txt", "No journal files were found."},
		{"2", "", "journalctl: exit status 2"},
	} {
		journal, _ = fakeJournal(t, map[string]string{"EXIT": tc.exit, "STDERR": tc.stderr})
		if _, err := journal.Queries(t.Context(), "", 1); err == nil || err.Error() != tc.want {
			t.Errorf("exit %s: %v, want %s", tc.exit, err, tc.want)
		}
	}
}

func TestParseQueries(t *testing.T) {
	// As named writes a query with a key, a view and an IPv6 client.
	const line = `{"MESSAGE":"client @0x7f 2001:db8::1#53/key k.example (a.test): ` +
		`view inside: query: a.test IN A +E(0) (2001:db8::53)","__REALTIME_TIMESTAMP":"1"}`
	skipped := []string{
		`{"MESSAGE":"zone lab.test/IN: loaded serial 3","__REALTIME_TIMESTAMP":"2"}`,
		// A message that has bytes that are no text comes as numbers.
		`{"MESSAGE":[99,108],"__REALTIME_TIMESTAMP":"3"}`,
		"not JSON",
	}
	got := parseQueries(strings.Join(append(skipped, line), "\n") + "\n")
	want := []Query{{time.UnixMicro(1).UTC(), "2001:db8::1", "a.test", "A", "+E(0)"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}
