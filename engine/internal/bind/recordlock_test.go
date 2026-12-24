package bind

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// lockedZone makes a zone of testRecords and locks what it is given.
func lockedZone(t *testing.T, s *Zones, locks ...RecordLock) *Zone {
	t.Helper()
	z, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range locks {
		lock(t, s, l)
	}
	return z
}

func lock(t *testing.T, s *Zones, l RecordLock) {
	t.Helper()
	if _, err := s.LockRecords(t.Context(), "example.test", l); err != nil {
		t.Fatal(err)
	}
}

// lockList spells the locks of a zone as "name TYPE".
func lockList(t *testing.T, s *Zones, z *Zone) []string {
	t.Helper()
	locks, err := s.RecordLocks(z)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, l := range locks {
		list = append(list, l.Name+" "+l.Type)
	}
	return list
}

func TestLockRecords(t *testing.T) {
	s := testZones(t)
	z := lockedZone(t, s)
	got, err := s.LockRecords(t.Context(), "example.test",
		RecordLock{Name: "WWW.example.test.", Type: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if got != (RecordLock{Name: "www", Type: "A"}) {
		t.Errorf("got %+v", got)
	}
	_, err = s.LockRecords(t.Context(), "example.test", RecordLock{Name: "www", Type: "A"})
	wantError(t, "the same lock again", err, LockExists, "The A records of www are locked already.")

	lock(t, s, RecordLock{Name: "www", Type: "TXT"})
	lock(t, s, RecordLock{Name: "mail", Type: "A"})
	lock(t, s, RecordLock{Name: "@", Type: "NS"})
	wantLines(t, "locks", lockList(t, s, z), []string{"@ NS", "mail A", "www A", "www TXT"})

	www := RecordLock{Name: "www", Type: "A"}
	if err := s.UnlockRecords(t.Context(), "example.test", www); err != nil {
		t.Fatal(err)
	}
	wantLines(t, "left", lockList(t, s, z), []string{"@ NS", "mail A", "www TXT"})
	err = s.UnlockRecords(t.Context(), "example.test", www)
	wantError(t, "unlock it again", err, LockNotFound, "The A records of www are not locked.")

	locks, err := s.RecordLocks(z)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range locks {
		if err := s.UnlockRecords(t.Context(), "example.test", l); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(s.StateDir.locksPath("example.test")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file of the locks is still there: %v", err)
	}
}

func TestLockRecordsRefuses(t *testing.T) {
	s := testZones(t)
	z := lockedZone(t, s)
	long := strings.Repeat("x", maxLockComment+1)
	const comment = "A comment is one line of up to 256 bytes."
	for _, tc := range []struct {
		what, message string
		lock          RecordLock
	}{
		{"a name with a space", "Wrong name", RecordLock{Name: "a b", Type: "A"}},
		{"a name outside the zone", "Wrong name", RecordLock{Name: "www.other.", Type: "A"}},
		{"the SOA", `of the type "SOA"`, RecordLock{Name: "@", Type: "SOA"}},
		{"an unknown type", `of the type "LOC"`, RecordLock{Name: "www", Type: "LOC"}},
		{"two lines", comment, RecordLock{Name: "www", Type: "A", Comment: "one\ntwo"}},
		{"too long", comment, RecordLock{Name: "www", Type: "A", Comment: long}},
	} {
		_, err := s.LockRecords(t.Context(), "example.test", tc.lock)
		wantError(t, tc.what, err, InvalidRecord, tc.message)
	}
	wantLines(t, "locks", lockList(t, s, z), nil)

	_, err := s.LockRecords(t.Context(), "other.test", RecordLock{Name: "www", Type: "A"})
	wantError(t, "an unknown zone", err, ZoneNotFound, "There is no zone")
	err = s.UnlockRecords(t.Context(), "other.test", RecordLock{Name: "www", Type: "A"})
	wantError(t, "unlock in an unknown zone", err, ZoneNotFound, "There is no zone")
}

func TestLockStopsChanges(t *testing.T) {
	s := testZones(t)
	z := lockedZone(t, s, RecordLock{Name: "www", Type: "A", Comment: "web"})
	before := read(t, s.File("example.test"))
	id := z.Records("www", "A")[0].ID
	other := rr("www 300 A 192.0.2.9")
	set := []Record{rr("www 600 A 192.0.2.1")}

	for _, tc := range []struct {
		what   string
		change func(*Zone) error
	}{
		{"add an address", func(z *Zone) error {
			_, err := z.Add(rr("www A 192.0.2.2"))
			return err
		}},
		{"remove the record", func(z *Zone) error {
			_, err := z.Remove(id)
			return err
		}},
		{"replace the record", func(z *Zone) error {
			_, err := z.Apply([]Change{{Action: "replace", ID: id, Record: &other}})
			return err
		}},
		{"upsert another TTL", func(z *Zone) error {
			_, err := z.Apply([]Change{{Action: "upsert", Records: set}})
			return err
		}},
	} {
		_, err := s.Update(t.Context(), "example.test", tc.change)
		wantError(t, tc.what, err, RecordLocked, "www A (web)")
		if got := read(t, s.File("example.test")); got != before {
			t.Errorf("%s: the zone is\n%s", tc.what, got)
		}
	}
}

func TestLockLetsOtherChangesPass(t *testing.T) {
	s := testZones(t)
	lockedZone(t, s, RecordLock{Name: "www", Type: "A"})
	for _, line := range []string{"mail A 192.0.2.5", "www TXT hello"} {
		if _, err := s.add(t, "example.test", line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}

	same := []Record{rr("www 300 A 192.0.2.1")}
	z, err := s.Update(t.Context(), "example.test", func(z *Zone) error {
		_, err := z.Apply([]Change{{Action: "upsert", Records: same}})
		return err
	})
	if err != nil {
		t.Fatalf("an upsert of what is there: %v", err)
	}
	wantLines(t, "addresses", lines(z.Records("www", "A")), []string{"www 300 A 192.0.2.1"})
}

func TestLockKeepsTTL(t *testing.T) {
	s := testZones(t)
	lockedZone(t, s)
	if _, err := s.add(t, "example.test", "mail A 192.0.2.5"); err != nil {
		t.Fatal(err)
	}
	lock(t, s, RecordLock{Name: "mail", Type: "A"})

	_, err := s.Update(t.Context(), "example.test", func(z *Zone) error {
		return z.SetSOA(z.SOA(), 60)
	})
	wantError(t, "another default TTL", err, RecordLocked, "mail A")

	_, err = s.Update(t.Context(), "example.test", func(z *Zone) error {
		soa := z.SOA()
		soa.Minimum = 7200
		return z.SetSOA(soa, 3600)
	})
	if err != nil {
		t.Errorf("the same default TTL: %v", err)
	}
}

func TestLockReservesName(t *testing.T) {
	s := testZones(t)
	lockedZone(t, s, RecordLock{Name: "new", Type: "CNAME"})
	_, err := s.add(t, "example.test", "new CNAME www")
	wantError(t, "a record for a reserved name", err, RecordLocked, "new CNAME")
	if got := read(t, s.File("example.test")); strings.Contains(got, "new") {
		t.Errorf("the zone is\n%s", got)
	}
}

// A delegation at or above a locked name would have named refer clients elsewhere.
func TestLockStopsDelegation(t *testing.T) {
	s := testZones(t)
	lockedZone(t, s,
		RecordLock{Name: "www", Type: "A"}, RecordLock{Name: "host.sub", Type: "A"},
		RecordLock{Name: "child", Type: "DS"}, RecordLock{Name: "free", Type: "TXT"})
	before := read(t, s.File("example.test"))

	for _, tc := range []struct{ line, lock string }{
		{"www NS ns.example.net.", "www A"},
		{"WWW NS ns.example.net.", "www A"},
		{"sub NS ns.example.net.", "host.sub A"},
		{"free NS ns.example.net.", "free TXT"},
	} {
		_, err := s.add(t, "example.test", tc.line)
		wantError(t, tc.line, err, RecordLocked, "delegate locked names")
		wantError(t, tc.line, err, RecordLocked, tc.lock)
	}
	if got := read(t, s.File("example.test")); got != before {
		t.Errorf("the zone is\n%s", got)
	}

	// Elsewhere, below the name, and where the locked records are those of the parent.
	for _, line := range []string{
		"other NS ns.example.net.", "deep.www NS ns.example.net.", "child NS ns.example.net.",
	} {
		if _, err := s.add(t, "example.test", line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

// A delegation that was there before the lock stays editable.
func TestLockLetsAnOldDelegationChange(t *testing.T) {
	s := testZones(t)
	lockedZone(t, s)
	for _, line := range []string{"old A 192.0.2.5", "old NS ns.example.net."} {
		if _, err := s.Confirmed().add(t, "example.test", line); err != nil {
			t.Fatal(err)
		}
	}
	lock(t, s, RecordLock{Name: "old", Type: "A"})
	if _, err := s.add(t, "example.test", "old NS ns2.example.net."); err != nil {
		t.Error(err)
	}
}

func TestLockStopsRestoreOfDelegation(t *testing.T) {
	s := testZones(t)
	lockedZone(t, s)
	z, err := s.Confirmed().Update(t.Context(), "example.test", func(z *Zone) error {
		_, err := z.Add(rr("www NS ns.example.net."))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	id := z.Records("www", "NS")[0].ID
	if _, err := s.Update(t.Context(), "example.test", func(z *Zone) error {
		_, err := z.Remove(id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	lock(t, s, RecordLock{Name: "www", Type: "A"})

	_, err = s.Restore(t.Context(), "example.test", history(t, s, "example.test", 2)[0].ID)
	wantError(t, "restore", err, RecordLocked, "delegate locked names")
}

func TestLockStopsDeleteAndRestore(t *testing.T) {
	s := testZones(t)
	lockedZone(t, s)
	if _, err := s.add(t, "example.test", "mail A 192.0.2.5"); err != nil {
		t.Fatal(err)
	}
	id := history(t, s, "example.test", 1)[0].ID
	mail := RecordLock{Name: "mail", Type: "A"}
	lock(t, s, mail)

	_, err := s.Delete(t.Context(), "example.test")
	wantError(t, "delete", err, RecordLocked, "mail A")
	err = s.CheckDelete(t.Context(), "example.test")
	wantError(t, "check", err, RecordLocked, "mail A")
	_, err = s.Restore(t.Context(), "example.test", id)
	wantError(t, "restore", err, RecordLocked, "mail A")

	if err := s.UnlockRecords(t.Context(), "example.test", mail); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(t.Context(), "example.test", id); err != nil {
		t.Errorf("restore: %v", err)
	}
	if _, err := s.Delete(t.Context(), "example.test"); err != nil {
		t.Errorf("delete: %v", err)
	}
}

func TestCreateForgetsLocks(t *testing.T) {
	s := testZones(t)
	z := lockedZone(t, s, RecordLock{Name: "www", Type: "A"})
	if err := os.Remove(s.File("example.test")); err != nil {
		t.Fatal(err)
	}
	config := read(t, s.Conf.Path)
	writeFile(t, s.Conf.Path, config+"reject me;\n")
	if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err == nil {
		t.Fatal("named-checkconf did not reject it")
	}
	if len(lockList(t, s, z)) != 1 {
		t.Error("a failed create removed the lock")
	}
	writeFile(t, s.Conf.Path, config)
	if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err != nil {
		t.Fatal(err)
	}
	wantLines(t, "locks", lockList(t, s, z), nil)
}
