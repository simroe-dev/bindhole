package bind

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const mirrored = `$TTL 3600
@	IN	SOA	ns hostmaster 5 14400 3600 1209600 3600
@	IN	NS	ns
; the web server
www	IN	A	192.0.2.1
ns	IN	A	192.0.2.53
`

// contentOf is what a server would publish of z.
func contentOf(z *Zone) Content {
	return Content{SOA: z.SOA(), DefaultTTL: z.DefaultTTL(), Records: z.Records("", "")}
}

func unedited(*Zone) bool { return true }

func mirrorZone(t *testing.T, s *Zones, want Content) *Zone {
	t.Helper()
	z, err := s.Mirror(t.Context(), "example.test", want, unedited)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func TestMirrorOfTheSameChangesNothing(t *testing.T) {
	s := testZones(t)
	s.put(t, "example.test", mirrored)
	z, err := s.Get("example.test")
	if err != nil {
		t.Fatal(err)
	}
	if got := mirrorZone(t, s, contentOf(z)).SOA().Serial; got != 5 {
		t.Errorf("the serial is %d, want 5", got)
	}
}

func TestMirrorKeepsTheLinesOfWhatStays(t *testing.T) {
	s := testZones(t)
	path := s.put(t, "example.test", mirrored)
	z, err := s.Get("example.test")
	if err != nil {
		t.Fatal(err)
	}
	want := contentOf(z)
	want.SOA.Serial = 9
	want.Records = slices.DeleteFunc(want.Records, func(r Record) bool { return r.Name == "ns" })
	want.Records = append(want.Records, Record{Name: "mail", Type: "A", Data: []string{"192.0.2.2"}},
		Record{Name: "ns", Type: "A", Data: []string{"192.0.2.54"}})
	got := mirrorZone(t, s, want)
	if got.SOA().Serial != 9 {
		t.Errorf("the serial is %d, want 9", got.SOA().Serial)
	}
	text := read(t, path)
	for _, line := range []string{"; the web server\nwww", "192.0.2.54", "mail"} {
		if !strings.Contains(text, line) {
			t.Errorf("%q is not in\n%s", line, text)
		}
	}
	if strings.Contains(text, "192.0.2.53") {
		t.Errorf("the old address is still there:\n%s", text)
	}
}

// Changed contents under the serial of the file would not reach secondaries.
func TestMirrorRaisesASerialThatIsNotNewer(t *testing.T) {
	s := testZones(t)
	s.put(t, "example.test", mirrored)
	z, err := s.Get("example.test")
	if err != nil {
		t.Fatal(err)
	}
	want := contentOf(z)
	want.SOA.Serial = 2
	want.Records = slices.DeleteFunc(want.Records, func(r Record) bool { return r.Name == "www" })
	if got := mirrorZone(t, s, want).SOA().Serial; got != 6 {
		t.Errorf("the serial is %d, want 6", got)
	}
}

func TestMirrorLeavesAnEditedZone(t *testing.T) {
	s := testZones(t)
	path := s.put(t, "example.test", mirrored)
	want := Content{DefaultTTL: 3600}
	_, err := s.Mirror(t.Context(), "example.test", want, func(*Zone) bool { return false })
	if !errors.Is(err, ErrEdited) || read(t, path) != mirrored {
		t.Errorf("mirrored over the edits: %v", err)
	}
}

func TestAdoptAndDiscard(t *testing.T) {
	s := testZones(t)
	s.Serial = SerialIncrement
	want := Content{
		SOA: SOA{MName: "ns.example.net.", RName: "hostmaster.example.net.", Serial: 40,
			Refresh: 14400, Retry: 3600, Expire: 1209600, Minimum: 3600},
		DefaultTTL: 3600,
		Records:    []Record{{Name: "@", Type: "NS", Data: []string{"ns.example.net."}}},
	}
	z, err := s.Adopt(t.Context(), "new.test", want)
	if err != nil {
		t.Fatal(err)
	}
	if z.SOA().Serial != 40 {
		t.Errorf("the serial is %d, want 40", z.SOA().Serial)
	}
	lock := RecordLock{Name: "@", Type: "NS"}
	if err := s.SetRecordLocks(t.Context(), "new.test", []RecordLock{lock}); err != nil {
		t.Fatal(err)
	}
	if err := s.Discard(t.Context(), "new.test", unedited); err != nil {
		t.Fatal(err)
	}
	if locks, err := s.StateDir.recordLocks("new.test"); err != nil || len(locks) > 0 {
		t.Errorf("locks stay: %v, %v", locks, err)
	}
	// The backup has serial 40: a new zone of the name has to start after it.
	want.SOA.Serial = 3
	z, err = s.Adopt(t.Context(), "new.test", want)
	if err != nil {
		t.Fatal(err)
	}
	if z.SOA().Serial != 41 {
		t.Errorf("the serial is %d, want 41", z.SOA().Serial)
	}
}
