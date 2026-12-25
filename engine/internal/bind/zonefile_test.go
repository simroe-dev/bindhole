package bind

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"bindhole/engine/internal/refusal"
)

var (
	testSOA     = SOA{Refresh: 14400, Retry: 3600, Expire: 1209600, Minimum: 3600}
	testRecords = []Record{rr("@ NS ns.example.net."), rr("www 300 A 192.0.2.1")}
)

// testZones returns an empty directory of zones, in which it is always the
// 15 December 2026.
func testZones(t *testing.T) *Zones {
	t.Helper()
	conf := testConf(t)
	return &Zones{
		Dir:       filepath.Join(filepath.Dir(conf.Path), "zones"),
		StateDir:  conf.StateDir,
		Checkzone: fakeCheckzone(t),
		Conf:      conf,
		Serial:    SerialDate,
		Cache:     &Cache{}, // so that the tests see what reads keep
		now:       func() time.Time { return time.Date(2026, 12, 15, 0, 0, 0, 0, time.Local) },
	}
}

// put writes a zone file by hand.
func (s *Zones) put(t *testing.T, zone, text string) string {
	t.Helper()
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, s.File(zone), text)
	return s.File(zone)
}

func (s *Zones) add(t *testing.T, zone, line string) (*Zone, error) {
	t.Helper()
	return s.Update(t.Context(), zone, func(z *Zone) error {
		_, err := z.Add(rr(line))
		return err
	})
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()
}

func TestCreate(t *testing.T) {
	s := testZones(t)
	z, err := s.Create(t.Context(), "Example.Test.", testSOA, 3600, testRecords)
	if err != nil {
		t.Fatal(err)
	}
	if z.Name() != "example.test" || z.SOA().Serial != 2026121500 {
		t.Errorf("got the zone %s with the serial %d", z.Name(), z.SOA().Serial)
	}
	want := `; Zone file of example.test. Created by bindhole.
$TTL 3600
@	IN	SOA	ns.example.net. hostmaster (
		2026121500 ; serial
		14400      ; refresh
		3600       ; retry
		1209600    ; expire
		3600       ; minimum
		)
@	IN	NS	ns.example.net.
www	300	IN	A	192.0.2.1
`
	path := filepath.Join(s.Dir, "example.test.zone")
	if got := read(t, path); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := mode(t, path); got != 0o644 { // named is another user
		t.Errorf("the mode of the file is %v", got)
	}
	wantLines(t, "files", files(t, s.Dir), []string{"example.test.zone"})
	statement := "zone \"example.test\" {\n\ttype primary;\n\tfile \"" + path + "\";\n};\n"
	if got := read(t, s.Conf.ZoneConf); got != statement {
		t.Errorf("got\n%s\nwant\n%s", got, statement)
	}
	wantLines(t, "notes", s.Notes(t.Context(), z.Name()), nil)

	_, err = s.Create(t.Context(), "EXAMPLE.test", testSOA, 60, testRecords)
	wantError(t, "create it again", err, refusal.ZoneExists, `There is already a zone "example.test".`)
	if read(t, path) != want || read(t, s.Conf.ZoneConf) != statement {
		t.Error("that has changed the files")
	}

	if _, err := s.Create(t.Context(), strings.Repeat("a.", 99)+"aa", testSOA, 60, testRecords); err != nil {
		t.Errorf("the longest name: %v", err)
	}
}

func TestCreateRejects(t *testing.T) {
	s := testZones(t)
	for _, name := range []string{
		"", ".", "..", "/", "../x", "a/b", `a\b`, "a..b", ".a", "-a", "a-", "a b", "a\x00", "a\nb", "é", "a:b", "*", "$a", "a;b",
		strings.Repeat("a", 64), strings.Repeat("a.", 100) + "a",
	} {
		_, err := s.Create(t.Context(), name, testSOA, 3600, testRecords)
		wantError(t, fmt.Sprintf("%q", name), err, refusal.InvalidZone, "name")
	}
	for _, tc := range []struct {
		zone         string
		records      []Record
		key, message string
	}{
		{"example.test", nil, refusal.InvalidZone, "The zone needs an NS record for its own name, which is @."},
		{"example.test", []Record{rr("sub NS ns.example.net.")}, refusal.InvalidZone, "The zone needs an NS record"},
		{"example.test", append(testRecords, rr("mail A 1")), refusal.InvalidRecord, "Wrong address"},
		{"example.test", append(testRecords, rr("@ TXT reject_me")), refusal.ZoneRejected, "line 11: near 'reject me': syntax error"},
		{"2.0.192.in-addr.arpa", testRecords, refusal.InvalidZone, "Wrong rname: the name is missing."},
	} {
		_, err := s.Create(t.Context(), tc.zone, testSOA, 3600, tc.records)
		wantError(t, tc.message, err, tc.key, tc.message)
	}
	_, err := s.Create(t.Context(), "example.test", testSOA, 1<<31, testRecords)
	wantError(t, "a long TTL", err, refusal.InvalidZone, "The default TTL")
	wantLines(t, "files", files(t, s.Dir), nil)
	if got := read(t, s.Conf.ZoneConf); got != "" {
		t.Errorf("the statements are\n%s", got)
	}
}

// bindholed writes zones as root, so only root may be able to change their
// directory.
func TestDirOfOthers(t *testing.T) {
	for name, spoil := range map[string]func(dir string) error{
		"everyone may write":   func(dir string) error { return os.Chmod(dir, 0o777) },
		"its group may write":  func(dir string) error { return os.Chmod(dir, 0o775) },
		"it is another user's": func(dir string) error { return os.Chown(dir, 1, 1) },
		"another user made the link to it": func(dir string) error {
			moved := dir + ".moved"
			return errors.Join(os.Rename(dir, moved), os.Symlink(moved, dir), os.Lchown(dir, 1, 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := testZones(t)
			if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err != nil {
				t.Fatal(err)
			}
			before := read(t, s.File("example.test"))
			if err := spoil(s.Dir); errors.Is(err, fs.ErrPermission) {
				t.Skip("only root can do this")
			} else if err != nil {
				t.Fatal(err)
			}

			_, created := s.Create(t.Context(), "new.test", testSOA, 3600, testRecords)
			_, updated := s.add(t, "example.test", "www A 192.0.2.1")
			_, deleted := s.Delete(t.Context(), "example.test")
			checked := s.CheckDelete(t.Context(), "example.test")
			_, got := s.Get("example.test")
			for what, err := range map[string]error{
				"create": created, "update": updated, "delete": deleted, "check": checked,
				"read": got,
			} {
				if err == nil || !strings.Contains(err.Error(), "changes no zones in "+s.Dir) {
					t.Errorf("%s: got %v", what, err)
				}
			}
			wantLines(t, "files", files(t, s.Dir), []string{"example.test.zone"})
			if got := read(t, s.File("example.test")); got != before {
				t.Errorf("the zone is\n%s", got)
			}
		})
	}
}

// A zone file may be a link, but only through directories that only root can change. Here
// it links to one in "via", which links to the file in "end".
func TestLinkedZoneFile(t *testing.T) {
	for name, open := range map[string]string{
		"only root changes them":                  "",
		"others change a directory on the way":    "via",
		"others change the directory of the file": "end",
	} {
		t.Run(name, func(t *testing.T) {
			s := testZones(t)
			if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err != nil {
				t.Fatal(err)
			}
			base := filepath.Dir(s.Dir)
			via, file := filepath.Join(base, "via"), filepath.Join(base, "end", "db.example")
			err := errors.Join(os.Mkdir(via, 0o755), os.Mkdir(filepath.Dir(file), 0o755),
				os.Rename(s.File("example.test"), file),
				os.Symlink("../via/db.example", s.File("example.test")),
				os.Symlink(file, filepath.Join(via, "db.example")))
			if open != "" {
				err = errors.Join(err, os.Chmod(filepath.Join(base, open), 0o775))
			}
			if err != nil {
				t.Fatal(err)
			}
			before := read(t, file)

			_, got := s.Get("example.test")
			_, updated := s.add(t, "example.test", "new A 192.0.2.99")

			if open == "" {
				if got != nil || updated != nil || read(t, file) == before {
					t.Errorf("read: %v, update: %v, changed: %v", got, updated, read(t, file) != before)
				}
				return
			}
			refused := "reads and changes no zones in " + filepath.Join(base, open)
			for what, err := range map[string]error{"read": got, "update": updated} {
				if err == nil || !strings.Contains(err.Error(), refused) {
					t.Errorf("%s: got %v", what, err)
				}
			}
			if now := read(t, file); now != before {
				t.Errorf("the file is\n%s", now)
			}
		})
	}
}

// There is either all of a new zone or nothing.
func TestCreateFails(t *testing.T) {
	s := testZones(t)
	check := func(what string) {
		t.Helper()
		wantLines(t, what+": zones", files(t, s.Dir), nil)
		wantLines(t, what+": files", files(t, filepath.Dir(s.Dir)), []string{"named.conf", "named.conf.bindhole", "state", "zones"})
		if got := read(t, s.Conf.ZoneConf); strings.Contains(got, "example.test") {
			t.Errorf("%s: the statements are\n%s", what, got)
		}
	}

	writeFile(t, s.Conf.Path, "include \""+s.Conf.ZoneConf+"\";\nreject me;\n")
	_, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
	wantError(t, "named-checkconf", err, refusal.ConfigRejected, s.Conf.Path+":2: unknown option 'reject me'.")
	check("named-checkconf")

	writeFile(t, s.Conf.Path, "include \""+s.Conf.ZoneConf+"\";\n")
	backups := filepath.Join(s.StateDir.Path, "backups")
	writeFile(t, backups, "not a directory")
	if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("without a backup: got %v", err)
	}
	check("without a backup")
	os.Remove(backups)

	s.Conf.Checkconf.Path = script(t, "echo '// by hand' >> '"+s.Conf.ZoneConf+"'").Path
	_, err = s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
	wantError(t, "a change by someone else", err, refusal.Busy, "Someone else has just changed "+s.Conf.ZoneConf)
	check("a change by someone else")

	s.Conf.Checkconf.Path = script(t, "echo '; by hand' > '"+s.File("example.test")+"'").Path
	_, err = s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
	wantError(t, "a zone by someone else", err, refusal.ZoneExists, `There is already a zone "example.test".`)
	if got := read(t, s.File("example.test")); got != "; by hand\n" {
		t.Errorf("got\n%s", got)
	}
}

func TestUpdate(t *testing.T) {
	s := testZones(t)
	before := strings.ReplaceAll(readFixture(t, "hand.zone"), "\n\n", "\n; caf\xe9\n") // not UTF-8
	path := s.put(t, "example.test", before)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	z, err := s.add(t, "Example.TEST.", "mail AAAA 2001:db8::2")
	if err != nil {
		t.Fatal(err)
	}
	if got := z.SOA().Serial; got != 2026121500 {
		t.Errorf("the serial is %d", got)
	}
	want := strings.Replace(before, "2026121400", "2026121500", 1)
	want = strings.Replace(want, "mail\t\tA\t192.0.2.2\n", "mail\t\tA\t192.0.2.2\nmail\t\tAAAA\t2001:db8::2\n", 1)
	if got := read(t, path); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := mode(t, path); got != 0o640 {
		t.Errorf("the mode of the file is %v", got)
	}
	wantLines(t, "files", files(t, s.Dir), []string{"example.test.zone"})

	// The old content is in the backups, which only root can read.
	wantBackups(t, s.StateDir, map[string]string{"example.test": before})
	dir := filepath.Join(s.StateDir.Path, "backups")
	backups := files(t, dir)
	if d, f := mode(t, dir).Perm(), mode(t, filepath.Join(dir, backups[0])); d != 0o700 || f != 0o600 {
		t.Errorf("the modes of the backups are %v and %v", d, f)
	}
}

func TestUpdateWithoutChange(t *testing.T) {
	s := testZones(t)
	path := s.put(t, "example.test", head)
	old := mode(t, path)
	if _, err := s.Update(t.Context(), "example.test", func(*Zone) error { return nil }); err != nil {
		t.Error(err)
	}
	backups := files(t, filepath.Join(s.StateDir.Path, "backups"))
	if got := read(t, path); got != head || mode(t, path) != old || backups != nil {
		t.Errorf("the file has changed:\n%s", got)
	}
}

// Whatever goes wrong, the file stays as it is.
func TestUpdateFails(t *testing.T) {
	s := testZones(t)
	path := s.put(t, "example.test", head)
	failure := errors.New("no")
	if _, err := s.Update(t.Context(), "example.test", func(z *Zone) error {
		z.Add(rr("www A 192.0.2.1"))
		return failure
	}); err != failure {
		t.Errorf("the change fails: got %v", err)
	}
	_, err := s.add(t, "example.test", "www TXT reject_me")
	wantError(t, "named-checkzone", err, refusal.ZoneRejected, "line 4: near 'reject me': syntax error")
	if got := files(t, filepath.Join(s.StateDir.Path, "backups")); got != nil {
		t.Errorf("there are backups of a file that has not changed: %q", got)
	}

	s.Checkzone.Path = "/nonexistent/named-checkzone"
	if _, err := s.add(t, "example.test", "www A 192.0.2.1"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without named-checkzone: got %v", err)
	}

	s.Checkzone = fakeCheckzone(t)
	if err := os.MkdirAll(s.StateDir.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.StateDir.Path, "backups"), "not a directory")
	if _, err := s.add(t, "example.test", "www A 192.0.2.1"); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("without a backup: got %v", err)
	}

	if got := read(t, path); got != head {
		t.Errorf("the file has changed:\n%s", got)
	}
	wantLines(t, "files", files(t, s.Dir), []string{"example.test.zone"})
}

// Someone with an editor does not know about the lock of bindhole.
func TestUpdateNoticesOthers(t *testing.T) {
	s := testZones(t)
	path := s.put(t, "example.test", head)
	s.Checkzone = script(t, "echo '; by hand' >> '"+path+"'")
	_, err := s.add(t, "example.test", "www A 192.0.2.1")
	wantError(t, "update", err, refusal.Busy, "Someone else has just changed "+path)
	if got := read(t, path); got != head+"; by hand\n" {
		t.Errorf("got\n%s", got)
	}
	wantLines(t, "files", files(t, s.Dir), []string{"example.test.zone"})
}

func TestUpdateKeepsSymlink(t *testing.T) {
	s := testZones(t)
	s.put(t, "other.test", head)
	target := filepath.Join(t.TempDir(), "db.example.test")
	writeFile(t, target, head)
	link := s.File("example.test")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.add(t, "example.test", "www A 192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("the link is gone: %s, %v", got, err)
	}
	if got := read(t, target); !strings.Contains(got, "192.0.2.1") {
		t.Errorf("the target is unchanged:\n%s", got)
	}

	if _, err := s.Delete(t.Context(), "example.test"); err != nil {
		t.Fatal(err)
	}
	wantLines(t, "files", files(t, s.Dir), []string{"other.test.zone"})
	read(t, target) // only the link is gone
}

func TestUpdatesDoNotGetLost(t *testing.T) {
	s := testZones(t)
	s.put(t, "example.test", head)
	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			other := *s // like another process, it shares nothing but the files
			if _, err := other.add(t, "example.test", fmt.Sprintf("h%d A 192.0.2.%d", i, i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	z, err := s.Get("example.test")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(z.Records("", "A")); got != n {
		t.Errorf("%d of %d records are there", got, n)
	}
	if got := z.SOA().Serial; got != 2026121500+n-1 {
		t.Errorf("the serial is %d", got)
	}
}

func TestLockTimeout(t *testing.T) {
	s := testZones(t)
	s.put(t, "example.test", head)
	unlock, err := s.StateDir.Lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Changes of a zone do not wait for others that only concern named.conf, or another zone.
	if _, err := s.add(t, "example.test", "www A 192.0.2.1"); err != nil {
		t.Errorf("update: %v", err)
	}
	// Create runs named-checkzone before it waits, which takes a while on a busy machine.
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err = s.Create(ctx, "other.test", testSOA, 3600, testRecords)
	wantError(t, "create", err, refusal.Busy, "Another change is still running.")
	_, err = s.Delete(ctx, "example.test")
	wantError(t, "delete", err, refusal.Busy, "Another change is still running.")
	_, err = s.Conf.SetOptions(ctx, nil)
	wantError(t, "set options", err, refusal.Busy, "Another change is still running.")
	unlock()

	unlock, err = s.StateDir.LockZone(t.Context(), "example.test")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel = context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = s.Update(ctx, "Example.test.", func(*Zone) error { return nil })
	wantError(t, "update", err, refusal.Busy, "Another change is still running.")
	_, err = s.Create(t.Context(), "other.test", testSOA, 3600, testRecords)
	if err != nil {
		t.Errorf("create another zone: %v", err)
	}
}

func TestDelete(t *testing.T) {
	s := testZones(t)
	s.put(t, "example.test", head)
	s.put(t, "other.test", head)
	const others = "// x\nzone \"other.test\" { file \"y\"; };\n"
	writeFile(t, s.Conf.ZoneConf, "zone \"example.test\" { file \"x\"; };\n"+others)
	if z, err := s.Delete(t.Context(), "Example.test."); err != nil || z.Name() != "example.test" {
		t.Fatalf("got %v, %v", z, err)
	}
	wantLines(t, "files", files(t, s.Dir), []string{"other.test.zone"})
	if got := read(t, s.Conf.ZoneConf); got != others {
		t.Errorf("the statements are\n%s", got)
	}
	backups := map[string]string{"example.test": head, "named.conf.bindhole": "zone \"example.test\" { file \"x\"; };\n" + others}
	wantBackups(t, s.StateDir, backups)
	_, err := s.Delete(t.Context(), "example.test")
	wantError(t, "delete it again", err, refusal.ZoneNotFound, `There is no zone "example.test".`)

	// named may not know a zone that someone made by hand.
	writeFile(t, s.Conf.ZoneConf, "")
	if _, err := s.Delete(t.Context(), "other.test"); err != nil {
		t.Error(err)
	}
	wantLines(t, "files", files(t, s.Dir), nil)
	backups["other.test"] = head
	wantBackups(t, s.StateDir, backups)
}

func TestDeleteFails(t *testing.T) {
	s := testZones(t)
	path := s.put(t, "example.test", head)
	const statement = "zone \"example.test\" { file \"x\"; };\n"
	writeFile(t, s.Conf.ZoneConf, statement)
	check := func(what string) {
		t.Helper()
		if got := read(t, path); got != head {
			t.Errorf("%s: the zone is\n%s", what, got)
		}
		if got := read(t, s.Conf.ZoneConf); !strings.HasPrefix(got, statement) {
			t.Errorf("%s: the statements are\n%s", what, got)
		}
		wantLines(t, what+": files", files(t, filepath.Dir(s.Dir)), []string{"named.conf", "named.conf.bindhole", "state", "zones"})
	}

	writeFile(t, s.Conf.Path, "include \""+s.Conf.ZoneConf+"\";\nreject me;\n")
	_, err := s.Delete(t.Context(), "example.test")
	wantError(t, "named-checkconf", err, refusal.ConfigRejected, s.Conf.Path+":2: unknown option 'reject me'.")
	check("named-checkconf")

	writeFile(t, s.Conf.Path, "include \""+s.Conf.ZoneConf+"\";\n")
	s.Conf.Checkconf.Path = script(t, "echo '// by hand' >> '"+s.Conf.ZoneConf+"'").Path
	_, err = s.Delete(t.Context(), "example.test")
	wantError(t, "a change by someone else", err, refusal.Busy, "Someone else has just changed "+s.Conf.ZoneConf)
	check("a change by someone else")
	wantBackups(t, s.StateDir, map[string]string{})

	s.Conf.Checkconf.Path = script(t, "echo '; by hand' >> '"+path+"'").Path
	_, err = s.Delete(t.Context(), "example.test")
	wantError(t, "a new record by someone else", err, refusal.Busy, "Someone else has just changed "+path)
	if got := read(t, path); got != head+"; by hand\n" {
		t.Errorf("the zone is\n%s", got)
	}
	wantBackups(t, s.StateDir, map[string]string{})
}

func TestCommitRemoval(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "zone")
	writeFile(t, file, "x")
	busy := errors.New("busy")
	reverted := false
	ok := func() error { return nil }
	revert := func() error { reverted = true; return nil }

	fail := func() error { return busy }
	if err := commitRemoval(fail, revert, file); !errors.Is(err, busy) || reverted {
		t.Errorf("a failed commit: got %v, reverted: %t", err, reverted)
	}
	if got := read(t, file); got != "x" {
		t.Errorf("the file is %q", got)
	}

	// A directory with a file in it cannot be removed, not even by root.
	if err := commitRemoval(ok, revert, dir); !errors.Is(err, syscall.ENOTEMPTY) || !reverted {
		t.Errorf("a failed removal: got %v, reverted: %t", err, reverted)
	}
	err := commitRemoval(ok, fail, dir)
	if !errors.Is(err, busy) || !strings.Contains(err.Error(), "directory not empty") {
		t.Errorf("a failed revert: got %v", err)
	}
}

func TestRevert(t *testing.T) {
	s := testZones(t)
	unlock, err := s.StateDir.Lock(t.Context()) // makes the state directory
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	const statement = "zone \"example.test\" { file \"x\"; };\n"
	writeFile(t, s.Conf.ZoneConf, statement)
	change, err := s.Conf.RemoveZone(t.Context(), "example.test")
	if err != nil {
		t.Fatal(err)
	}
	defer change.Discard()
	if err := change.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := change.Revert(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := read(t, s.Conf.ZoneConf); got != statement {
		t.Errorf("the statements are\n%s", got)
	}
}

func TestGetUnknownZone(t *testing.T) {
	s := testZones(t)
	s.put(t, "example.test", head)
	writeFile(t, s.StateDir.Path+".zone", head)
	for _, name := range []string{"", "other.test", "test", "example.test.zone", "../state", "./example.test", "example.test/"} {
		_, err := s.Get(name)
		wantError(t, name, err, refusal.ZoneNotFound, fmt.Sprintf("There is no zone %q.", name))
	}
}

func TestUnsupportedZone(t *testing.T) {
	s := testZones(t)
	const text = head + "$INCLUDE other\n"
	path := s.put(t, "example.test", text)
	message := "bindhole cannot edit " + path + ": line 4: $INCLUDE is not supported."
	_, err := s.Get("example.test")
	wantError(t, "get", err, refusal.ZoneUnsupported, message)
	_, err = s.add(t, "example.test", "www A 192.0.2.1")
	wantError(t, "update", err, refusal.ZoneUnsupported, message)
	_, err = s.Delete(t.Context(), "example.test")
	wantError(t, "delete", err, refusal.ZoneUnsupported, message)
	if got := read(t, path); got != text {
		t.Errorf("the file has changed:\n%s", got)
	}
}

// An edit could make named refuse these zones.
func TestZoneWithJournal(t *testing.T) {
	s := testZones(t)
	path := s.put(t, "example.test", head)
	target := filepath.Join(t.TempDir(), "db.link.test")
	writeFile(t, target, head)
	if err := os.Symlink(target, s.File("link.test")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ zone, path string }{
		{"example.test", path}, {"link.test", s.File("link.test")}, {"link.test", target},
	} {
		if _, err := s.Get(tc.zone); err != nil {
			t.Errorf("without a journal: %v", err)
		}
		journal := tc.path + ".jnl"
		writeFile(t, journal, "")
		_, err := s.add(t, tc.zone, "www A 192.0.2.1")
		wantError(t, "update", err, refusal.ZoneUnsupported, "named has a journal for this zone, "+journal)
		_, err = s.Delete(t.Context(), tc.zone)
		wantError(t, "delete", err, refusal.ZoneUnsupported, "named has a journal for this zone, "+journal)
		if got := read(t, tc.path); got != head {
			t.Errorf("the file has changed:\n%s", got)
		}
		os.Remove(journal)
	}

	writeFile(t, s.File("new.test")+".jnl", "") // a leftover
	_, err := s.Create(t.Context(), "new.test", testSOA, 3600, testRecords)
	wantError(t, "create", err, refusal.ZoneUnsupported, "named has a journal for this zone")
	wantLines(t, "files", files(t, s.Dir), []string{"example.test.zone", "link.test.zone", "new.test.zone.jnl"})
}

func TestList(t *testing.T) {
	s := testZones(t)
	if got, err := s.List(); got != nil || err != nil {
		t.Errorf("without a directory: got %q, %v", got, err)
	}
	for _, name := range []string{
		"b.test.zone", "a.test.zone", "2.0.192.in-addr.arpa.zone", "broken.test.zone",
		"db.example.test", ".bindhole-123", ".zone", "Upper.test.zone", "a b.zone", "c.test.zone~",
	} {
		s.put(t, "x", "")
		if err := os.Rename(s.File("x"), filepath.Join(s.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(s.Dir, "dir.test.zone"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := s.List()
	if err != nil {
		t.Error(err)
	}
	wantLines(t, "zones", got, []string{"2.0.192.in-addr.arpa", "a.test", "b.test", "broken.test"})
}

func TestNotes(t *testing.T) {
	s := testZones(t)
	writeFile(t, s.Conf.ZoneConf, "zone \"example.test\" { };\n")
	for text, want := range map[string][]string{
		head:                 {},
		head + "; warn me":   {"example.test/MX 'mail.example.test' has no address records (A or AAAA)"},
		head + "; reject me": {"line 4: near 'reject me': syntax error"},
	} {
		s.put(t, "example.test", text)
		z, err := s.Get("example.test")
		if err != nil {
			t.Fatal(err)
		}
		wantLines(t, text, s.Notes(t.Context(), z.Name()), want)
	}
	s.Checkzone.Path = "/nonexistent/named-checkzone"
	s.put(t, "example.test", head) // a new version, as the verdict on the last one stays
	z := mustParse(t, head)
	if got := s.Notes(t.Context(), z.Name()); len(got) != 1 || !strings.Contains(got[0], "/nonexistent/named-checkzone") {
		t.Errorf("without named-checkzone: got %q", got)
	}
	writeFile(t, s.Conf.ZoneConf, "")
	if got := s.Notes(t.Context(), z.Name()); len(got) != 2 || !strings.HasPrefix(got[1], "named does not know this zone.") {
		t.Errorf("without a statement: got %q", got)
	}
}

func TestNextSerial(t *testing.T) {
	for _, tc := range []struct {
		style     string
		old, want uint32
	}{
		{SerialDate, 0, 2026121500},
		{SerialDate, 7, 2026121500},
		{SerialDate, 1765843140, 2026121500}, // seconds since 1970
		{SerialDate, 2026121499, 2026121500},
		{SerialDate, 2026121500, 2026121501},
		{SerialDate, 2026121599, 2026121600}, // the 101st change of the day
		{SerialDate, 2026121600, 2026121601},
		{SerialDate, 2027010100, 2027010101},
		// Others would take the date for older than these.
		{SerialDate, 4173605147, 4173605148},
		{SerialDate, 3000000000, 3000000001},
		// And for newer than these, as serials go round in a circle.
		{SerialDate, 4173605149, 2026121500},
		{SerialDate, 4294967295, 2026121500},
		{SerialIncrement, 0, 1},
		{SerialIncrement, 7, 8},
		{SerialIncrement, 2026121500, 2026121501},
		{SerialIncrement, 4294967295, 1}, // some take 0 for a special value
	} {
		s := testZones(t)
		s.Serial = tc.style
		if got := s.nextSerial(tc.old); got != tc.want {
			t.Errorf("%s: %d follows %d, want %d", tc.style, got, tc.old, tc.want)
		}
	}
}

// Only "not found" means that there is no journal.
func TestCheckJournalFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	if err := checkJournal(filepath.Join(file, "zone")); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("got %v", err)
	}
}

func TestCommitNewZone(t *testing.T) {
	refused := refusal.New(refusal.Busy, "no")
	commit := func() error { return refused }
	dir := t.TempDir()
	file := filepath.Join(dir, "zone")
	writeFile(t, file, "")
	if err := commitNewZone(commit, file); !errors.Is(err, refused) {
		t.Errorf("got %v", err)
	}
	wantLines(t, "files", files(t, dir), nil)

	// A directory with a file in it cannot be removed, not even by root.
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "x"), "")
	err := commitNewZone(commit, full)
	if _, refusal := errors.AsType[*refusal.Error](err); refusal || !errors.Is(err, syscall.ENOTEMPTY) {
		t.Errorf("a file that stays: got %v", err)
	}
}
