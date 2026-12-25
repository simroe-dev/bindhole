package bind

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/refusal"
)

const www, mail = "www 300 A 192.0.2.1", "mail A 192.0.2.5"

// newHistory creates a zone with one version, by adding a record.
func newHistory(t *testing.T, s *Zones, zone, line string) {
	t.Helper()
	if _, err := s.Create(t.Context(), zone, testSOA, 3600, testRecords); err != nil {
		t.Fatal(err)
	}
	if _, err := s.add(t, zone, line); err != nil {
		t.Fatal(err)
	}
}

func history(t *testing.T, s *Zones, zone string, count int) []Version {
	t.Helper()
	h, err := s.History(zone, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Versions) != count {
		t.Fatalf("%s has %d versions, want %d: %+v", zone, len(h.Versions), count, h.Versions)
	}
	return h.Versions
}

func wantDeleted(t *testing.T, s *Zones, zone string, deleted bool) {
	t.Helper()
	h, err := s.History(zone, "")
	if err != nil || h.Deleted != deleted {
		t.Errorf("%s: deleted is %t, %v", zone, h.Deleted, err)
	}
}

func removeRecord(t *testing.T, s *Zones, zone, name string) {
	t.Helper()
	_, err := s.Update(t.Context(), zone, func(z *Zone) error {
		_, err := z.Remove(z.Records(name, "A")[0].ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func restored(t *testing.T, s *Zones, zone, id string) ([]string, uint32) {
	t.Helper()
	z, err := s.Restore(t.Context(), zone, id)
	if err != nil {
		t.Fatal(err)
	}
	return lines(z.Records("", "A")), z.SOA().Serial
}

func TestHistory(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	removeRecord(t, s, "example.test", "www")

	got := history(t, s, "example.test", 2) // the newest first
	wantLines(t, "removed last", lines(got[0].Removed), []string{www})
	wantLines(t, "added last", lines(got[0].Added), nil)
	wantLines(t, "added first", lines(got[1].Added), []string{mail})
	wantLines(t, "removed first", lines(got[1].Removed), nil)
	if got[0].Serial != 2026121501 || got[1].Serial != 2026121500 {
		t.Errorf("the serials are %d and %d", got[0].Serial, got[1].Serial)
	}
	if got[0].ID <= got[1].ID || !got[0].Replaced.After(got[1].Replaced) {
		t.Errorf("the versions are from %s and %s", got[0].ID, got[1].ID)
	}
}

func TestHistorySettings(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	for _, change := range []func(*Zone) error{
		func(z *Zone) error { return z.SetSOA(z.SOA(), 60) }, // the default TTL
		func(z *Zone) error {
			soa := z.SOA()
			soa.Refresh = 7200
			return z.SetSOA(soa, z.DefaultTTL())
		},
	} {
		if _, err := s.Update(t.Context(), "example.test", change); err != nil {
			t.Fatal(err)
		}
	}
	got := history(t, s, "example.test", 3)
	if !got[0].Settings || !got[1].Settings || got[2].Settings {
		t.Errorf("got %+v", got)
	}
}

func TestRestore(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	first := history(t, s, "example.test", 1)[0]

	addresses, serial := restored(t, s, "example.test", first.ID)
	wantLines(t, "addresses", addresses, []string{www})
	if serial != 2026121502 {
		t.Errorf("the serial is %d", serial)
	}

	// A restore is a change like any other, and so it can be undone.
	addresses, serial = restored(t, s, "example.test", history(t, s, "example.test", 2)[0].ID)
	wantLines(t, "addresses", addresses, []string{www, mail})
	if serial != 2026121503 {
		t.Errorf("the serial is %d", serial)
	}
}

// A version that the zone is like already changes nothing, not even the serial.
func TestRestoreWithoutChange(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	removeRecord(t, s, "example.test", "mail")
	before := read(t, s.File("example.test"))

	first := history(t, s, "example.test", 2)[1]
	if _, serial := restored(t, s, "example.test", first.ID); serial != 2026121502 {
		t.Errorf("the serial is %d", serial)
	}
	if got := read(t, s.File("example.test")); got != before {
		t.Errorf("the file is\n%s", got)
	}
	history(t, s, "example.test", 2)
}

func TestRestoreDeleted(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	if _, err := s.Delete(t.Context(), "example.test"); err != nil {
		t.Fatal(err)
	}
	// named.conf has backups as well, but it is no deleted zone.
	deleted, err := s.Deleted()
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "deleted", deleted, []string{"example.test"})
	wantDeleted(t, s, "example.test", true)
	last := history(t, s, "example.test", 2)[0]
	wantLines(t, "removed", lines(last.Removed), []string{"@ NS ns.example.net.", www, mail})

	addresses, serial := restored(t, s, "example.test", last.ID)
	wantLines(t, "addresses", addresses, []string{www, mail})
	if serial != 2026121502 { // newer than what other name servers may still have
		t.Errorf("the serial is %d", serial)
	}
	wantDeleted(t, s, "example.test", false)
	wantLines(t, "files", files(t, s.Dir), []string{"example.test.zone"})
	if got := read(t, s.Conf.ZoneConf); !strings.Contains(got, `zone "example.test"`) {
		t.Errorf("the statements are\n%s", got)
	}
	if deleted, err := s.Deleted(); err != nil || len(deleted) != 0 {
		t.Errorf("deleted: got %q, %v", deleted, err)
	}
}

// Secondaries may have any serial that the zone had before.
func TestRestoreDeletedAfterNewStart(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail) // leaves the serial at 2026121501
	remove := func() {
		t.Helper()
		if _, err := s.Delete(t.Context(), "example.test"); err != nil {
			t.Fatal(err)
		}
	}
	remove()
	z, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
	if err != nil {
		t.Fatal(err)
	}
	if serial := z.SOA().Serial; serial != 2026121502 {
		t.Errorf("the serial of the new zone is %d", serial)
	}
	// The deletion stays one, with the new zone in place.
	before := history(t, s, "example.test", 2)
	if !before[0].Deletion || before[1].Deletion || len(before[0].Added) != 0 {
		t.Errorf("after the new start: %+v", before)
	}
	remove()

	newest := history(t, s, "example.test", 3)[0]
	if _, serial := restored(t, s, "example.test", newest.ID); serial != 2026121503 {
		t.Errorf("the serial is %d", serial)
	}
}

func TestDeletedSince(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	before := time.Now()
	check := func(zone string, since time.Time, want bool) {
		t.Helper()
		got, err := s.DeletedSince(zone, since)
		if err != nil || got != want {
			t.Errorf("%s since %v: %v, %v", zone, since, got, err)
		}
	}
	check("example.test", before, false) // changes are no deletions
	if _, err := s.Delete(t.Context(), "example.test"); err != nil {
		t.Fatal(err)
	}
	check("example.test", before, true)
	check("example.test", time.Now(), false)
	check("other.test", before, false)
}

func TestRestoreRejects(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	id := history(t, s, "example.test", 1)[0].ID

	for _, wrong := range []string{"", "../x", "2026121500", "20200101T000000.000000Z"} {
		_, err := s.Restore(t.Context(), "example.test", wrong)
		wantError(t, wrong, err, refusal.VersionNotFound, "no such version")
	}
	_, err := s.Restore(t.Context(), "../x", id)
	wantError(t, "a wrong zone", err, refusal.ZoneNotFound, `There is no zone "../x".`)
}

// The name of one zone and a "-" can be the start of the name of another.
func TestHistoryOfSimilarNames(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "a.test", mail)
	newHistory(t, s, "a.test-b.com", "phone A 192.0.2.6")

	wantLines(t, "a.test", lines(history(t, s, "a.test", 1)[0].Added), []string{mail})
	other := history(t, s, "a.test-b.com", 1)[0]
	wantLines(t, "a.test-b.com", lines(other.Added), []string{"phone A 192.0.2.6"})
}

func TestKeepVersions(t *testing.T) {
	s := testZones(t)
	s.StateDir.Keep = 2
	newHistory(t, s, "example.test", mail)
	removeRecord(t, s, "example.test", "mail")
	removeRecord(t, s, "example.test", "www")

	got := history(t, s, "example.test", 2)
	if got[0].Serial != 2026121502 || got[1].Serial != 2026121501 {
		t.Errorf("the serials are %d and %d", got[0].Serial, got[1].Serial)
	}
	dir := filepath.Join(s.StateDir.Path, "backups")
	var left []string
	for _, name := range files(t, dir) {
		if strings.HasPrefix(name, "example.test-") {
			left = append(left, name)
		}
	}
	if len(left) != 2 {
		t.Errorf("the backups of the zone are %q", left)
	}
}

// A clock that has been set back must not cost the backup that was just made.
func TestKeepVersionsWithClockSetBack(t *testing.T) {
	s := testZones(t)
	s.StateDir.Keep = 1
	newHistory(t, s, "example.test", mail)
	made := history(t, s, "example.test", 1)[0].ID
	ahead := s.StateDir.BackupPath("example.test", "20991231T235959.000000Z")
	if err := os.Rename(s.StateDir.BackupPath("example.test", made), ahead); err != nil {
		t.Fatal(err)
	}
	removeRecord(t, s, "example.test", "mail")

	got := history(t, s, "example.test", 1)
	wantLines(t, "removed", lines(got[0].Removed), []string{mail})
}

func TestHistoryOfUnknownZone(t *testing.T) {
	s := testZones(t)
	if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err != nil {
		t.Fatal(err)
	}
	history(t, s, "example.test", 0) // a new zone has none yet

	for _, name := range []string{"", "other.test", "../x", "example.test.zone"} {
		_, err := s.History(name, "")
		wantError(t, name, err, refusal.ZoneNotFound, fmt.Sprintf("There is no zone %q.", name))
	}
}

func TestHistoryPages(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	for i := range historyPage {
		if _, err := s.add(t, "example.test", fmt.Sprintf("host%d A 192.0.2.9", i)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.History("example.test", "")
	if err != nil || len(first.Versions) != historyPage || !first.More {
		t.Fatalf("got %d versions, more %t, %v", len(first.Versions), first.More, err)
	}
	rest, err := s.History("example.test", first.Versions[historyPage-1].ID)
	if err != nil || len(rest.Versions) != 1 || rest.More {
		t.Fatalf("got %+v, %v", rest, err)
	}
	wantLines(t, "added first", lines(rest.Versions[0].Added), []string{mail})

	_, err = s.History("example.test", "../x")
	wantError(t, "a wrong version", err, refusal.VersionNotFound, "no such version")
}

func TestCheckDelete(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	file, statements := read(t, s.File("example.test")), read(t, s.Conf.ZoneConf)
	if err := s.CheckDelete(t.Context(), "example.test"); err != nil {
		t.Fatal(err)
	}
	if read(t, s.File("example.test")) != file || read(t, s.Conf.ZoneConf) != statements {
		t.Error("the check has changed a file")
	}
	history(t, s, "example.test", 1)

	// A statement that someone has written elsewhere, for a file of bindhole.
	s.put(t, "hand.test", file)
	writeFile(t, s.Conf.Path, read(t, s.Conf.Path)+"zone \"hand.test\" { type primary; file \"x\"; };\n")
	err := s.CheckDelete(t.Context(), "hand.test")
	wantError(t, "by hand", err, refusal.ConfigUnsupported, `named.conf has a statement for the zone "hand.test" outside of`)
}
