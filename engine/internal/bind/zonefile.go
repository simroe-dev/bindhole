// Package bind edits the zone files of BIND: their records, locks, history and guardrails.
package bind

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/safefile"
	"bindhole/engine/internal/statedir"
)

// Zones manages the directory of zone files. example.com is in
// example.com.zone; other files are left alone.
type Zones struct {
	Dir       string
	StateDir  statedir.Dir
	Checkzone program.Checkzone
	Conf      *namedconf.Conf   // gets a statement for each new zone
	Serial    string            // SerialDate or SerialIncrement
	Journal   *querylog.Journal // the query log for guardrails; without it, nothing counts as asked
	Cache     *Cache            // what reads keep; nil keeps nothing

	confirmed bool             // changes go past the guardrails
	now       func() time.Time // for the tests
}

// How to find the next serial of a zone.
const (
	SerialDate      = "date"      // 2026121500, 2026121501, ... on 15 December 2026
	SerialIncrement = "increment" // 1, 2, ...
)

const zoneSuffix = ".zone"

var zoneForm = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)*$`)

// zoneName normalizes a zone name and makes sure it is safe in a file name.
func zoneName(name string) (string, error) {
	zone := strings.ToLower(strings.TrimSuffix(name, "."))
	if !zoneForm.MatchString(zone) {
		return "", refusal.New(refusal.InvalidZone, "%q is not a valid name for a zone. Write other letters than a to z in Punycode (xn--...).", name)
	}
	if len(zone) > 200 { // file names have a limit, too
		return "", refusal.New(refusal.InvalidZone, "The name of the zone is too long.")
	}
	return zone, nil
}

// File returns the path of the file of a zone.
func (s *Zones) File(zone string) string { return filepath.Join(s.Dir, zone+zoneSuffix) }

// List returns the names of all zones.
func (s *Zones) List() ([]string, error) {
	files, err := os.ReadDir(s.Dir) // sorted by name
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var names []string
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), zoneSuffix)
		if zone, err := zoneName(name); ok && err == nil && zone == name && !f.IsDir() {
			names = append(names, name)
		}
	}
	return names, nil
}

// lock keeps other changes of the zone out meanwhile, and refuses a directory of zones that
// others than root could change.
func (s *Zones) lock(ctx context.Context, name string) (unlock func(), err error) {
	zone, err := zoneName(name)
	if err != nil {
		return nil, refusal.New(refusal.ZoneNotFound, "There is no zone %q.", name)
	}
	unlock, err = s.StateDir.LockZone(ctx, zone)
	if err != nil {
		return nil, err
	}
	if err := checkDir(s.Dir); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// readZone reads the file of a zone, if only root can have put it there.
func (s *Zones) readZone(zone string) (safefile.File, error) {
	if err := checkLinks(s.File(zone)); err != nil {
		return safefile.File{}, err
	}
	return safefile.Read(s.File(zone))
}

// maxLinks is as many links to one another as Linux follows.
const maxLinks = 40

// checkLinks checks the directory of a file, and of each link that leads on from there:
// whoever can change one of them could swap the file for any that root can read.
func checkLinks(path string) error {
	for range maxLinks {
		if err := checkDir(filepath.Dir(path)); err != nil {
			return err
		}
		target, err := os.Readlink(path)
		if err != nil {
			return nil // not a link, or nothing: reading it says which
		}
		if !filepath.IsAbs(target) {
			// The kernel goes up from the directory itself, not from a link to it.
			dir, err := filepath.EvalSymlinks(filepath.Dir(path))
			if err != nil {
				return err
			}
			target = filepath.Join(dir, target)
		}
		path = target
	}
	return fmt.Errorf("%s leads through more than %d links", path, maxLinks)
}

// checkDir refuses a directory that others than root can change, or that they
// made. bindholed reads and writes there as root, and on Fedora and openSUSE
// named may create files next to it. A directory that is missing is fine.
func checkDir(dir string) error {
	link, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !safefile.OwnedByRoot(link) || !safefile.OnlyRootChanges(info) {
		return fmt.Errorf("bindhole reads and changes no zones in %s, as others than root can change it: it has to belong to root, with no write access for group or others (see ls -ld %s)", dir, dir)
	}
	return nil
}

// Get reads a zone. Other readers can get the same one, so nobody changes it.
func (s *Zones) Get(name string) (*Zone, error) {
	f, err := s.find(name)
	if err != nil {
		return nil, err
	}
	return s.Cache.zone(f, func() (*Zone, error) {
		_, z, err := s.load(f.zone)
		return z, err
	})
}

// Summary returns what a list of zones shows of one.
func (s *Zones) Summary(name string) (Summary, error) {
	f, err := s.find(name)
	if err != nil {
		return Summary{}, err
	}
	return s.Cache.summary(f, func() (Summary, error) {
		z, err := s.Get(f.zone)
		if err != nil {
			return Summary{}, err
		}
		return z.Summary(), nil
	})
}

// find checks the file of a zone as a read of it does, without reading it.
func (s *Zones) find(name string) (zoneFile, error) {
	notFound := refusal.New(refusal.ZoneNotFound, "There is no zone %q.", name)
	zone, err := zoneName(name)
	if err != nil {
		return zoneFile{}, notFound
	}
	f := zoneFile{zone: zone, path: s.File(zone)}
	if err := checkLinks(f.path); err != nil {
		return zoneFile{}, err
	}
	path, err := filepath.EvalSymlinks(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return zoneFile{}, notFound
	}
	if err == nil {
		err = checkJournal(f.path, path)
	}
	if err != nil {
		return zoneFile{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return zoneFile{}, err
	}
	f.id = fileIDOf(info)
	return f, nil
}

// Notes returns what is wrong with a zone: named-checkzone's remarks, and a
// missing statement in named.conf.
func (s *Zones) Notes(ctx context.Context, zone string) []string {
	notes, err := s.checked(ctx, zone)
	if err != nil && notes == nil {
		notes = []string{err.Error()}
	}
	return append(slices.Clip(notes), s.Conf.ZoneNotes(ctx, zone, s.File(zone))...)
}

// checked returns what named-checkzone says of the file of a zone.
func (s *Zones) checked(ctx context.Context, zone string) ([]string, error) {
	f, err := s.find(zone)
	if err != nil {
		return nil, err
	}
	return s.Cache.check(f, func() ([]string, error) {
		// Others may wait for it, so someone who hangs up does not stop it.
		return s.Checkzone.Check(context.WithoutCancel(ctx), f.zone, f.path)
	})
}

func (s *Zones) load(name string) (safefile.File, *Zone, error) {
	notFound := refusal.New(refusal.ZoneNotFound, "There is no zone %q.", name)
	zone, err := zoneName(name)
	if err != nil {
		return safefile.File{}, nil, notFound
	}
	f, err := s.readZone(zone)
	if errors.Is(err, fs.ErrNotExist) {
		return safefile.File{}, nil, notFound
	}
	if err != nil {
		return safefile.File{}, nil, err
	}
	if err := checkJournal(s.File(zone), f.Path); err != nil {
		return safefile.File{}, nil, err
	}
	z, err := parseZone(zone+".", f.Text)
	if refused, ok := errors.AsType[*refusal.Error](err); ok {
		return safefile.File{}, nil, refusal.New(refused.Key, "bindhole cannot edit %s: %s.", s.File(zone), refused.Message)
	}
	return f, z, err
}

// checkJournal refuses a zone with a journal, which named keeps if it changes,
// signs or diffs the zone. Change such a file, and a restart before a reload
// leaves the zone unloaded.
func checkJournal(paths ...string) error {
	for _, path := range paths {
		_, err := os.Lstat(path + ".jnl")
		if err == nil {
			return refusal.New(refusal.ZoneUnsupported, "bindhole cannot edit %s: named has a journal for this zone, %s.jnl, "+
				"and might not load it any more after a change by someone else.", path, path)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("look for a journal of %s: %w", path, err)
		}
	}
	return nil
}

// Create makes a new zone. Its records need an NS record for the zone, and an
// address for a name server inside it. Missing SOA names get defaults.
func (s *Zones) Create(ctx context.Context, name string, soa SOA, defaultTTL uint32, records []Record) (*Zone, error) {
	zone, err := zoneName(name)
	if err != nil {
		return nil, err
	}
	z, err := newZone(zone+".", soa, defaultTTL, records)
	if err != nil {
		return nil, err
	}
	if err := s.checkGuardrails(ctx, &Zone{name: z.name}, z); err != nil {
		return nil, err
	}
	if err := s.createZone(ctx, zone, z, s.after(zone, 0)); err != nil {
		return nil, err
	}
	return z, nil
}

// serialRule chooses the serial of a new zone, under its lock.
type serialRule func() (uint32, error)

// after chooses a serial newer than all that the zone had, and than highest, which is one
// known from elsewhere, or 0.
func (s *Zones) after(zone string, highest uint32) serialRule {
	return func() (uint32, error) { return s.serialAfterBackups(zone, highest) }
}

// createZone serves Create, Import, Adopt and the revival of a deleted zone.
func (s *Zones) createZone(ctx context.Context, zone string, z *Zone, next serialRule) error {
	unlock, err := s.StateDir.LockZone(ctx, zone)
	if err != nil {
		return err
	}
	defer unlock()
	exists := refusal.New(refusal.ZoneExists, "There is already a zone %q.", zone)
	if _, err := os.Lstat(s.File(zone)); err == nil {
		return exists
	}
	if err := checkJournal(s.File(zone)); err != nil { // left over from an earlier zone
		return err
	}
	// Under the lock, so that no delete can add a newer serial meanwhile.
	serial, err := next()
	if err != nil {
		return err
	}
	if err := z.setSerial(serial); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	if err := checkDir(s.Dir); err != nil {
		return err
	}
	tmp, err := s.writeChecked(ctx, zone, s.Dir, z, s.Conf.Account.ForNamed())
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	unlockConf, err := s.StateDir.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlockConf()
	statement, err := s.Conf.AddZone(ctx, zone, s.File(zone))
	if err != nil {
		return err
	}
	defer statement.Discard()
	// Locks of a zone that someone removed by hand do not bind a new one.
	if err := s.saveRecordLocks(zone, nil); err != nil {
		return err
	}
	if err := safefile.Link(tmp, s.File(zone)); errors.Is(err, fs.ErrExist) {
		return exists
	} else if err != nil {
		return err
	}
	return commitNewZone(func() error { return statement.Commit(ctx) }, s.File(zone))
}

func commitNewZone(commit func() error, file string) error {
	err := commit()
	if err == nil {
		return nil
	}
	if left := os.Remove(file); left != nil {
		// %v, not %w: the API does not log an error that wraps a refusal.
		return fmt.Errorf("%v; cannot remove the new zone file: %w", err, left)
	}
	return err
}

// blankZone has only an SOA record, in the layout that most zone files use.
func blankZone(name string) (*Zone, error) {
	return parseZone(name, "; Zone file of "+name+" Created by bindhole.\n"+
		"$TTL 0\n"+
		"@\tIN\tSOA\t. . (\n"+
		"\t\t0          ; serial\n"+
		"\t\t0          ; refresh\n"+
		"\t\t0          ; retry\n"+
		"\t\t0          ; expire\n"+
		"\t\t0          ; minimum\n"+
		"\t\t)\n")
}

func newZone(name string, soa SOA, defaultTTL uint32, records []Record) (*Zone, error) {
	z, err := blankZone(name)
	if err != nil {
		return nil, err
	}
	list, err := z.arrange(records)
	if err != nil {
		return nil, err
	}
	ns := slices.IndexFunc(list, func(rec record) bool {
		return rec.Type == "NS" && strings.EqualFold(rec.name, name)
	})
	if ns < 0 {
		return nil, refusal.New(refusal.InvalidZone, "The zone needs an NS record for its own name, which is @.")
	}
	if soa.MName == "" {
		soa.MName = list[ns].Data[0]
	}
	// Not for reverse zones: nobody reads hostmaster.2.0.192.in-addr.arpa.
	if soa.RName == "" && !strings.HasSuffix(name, ".arpa.") {
		soa.RName = "hostmaster"
	}
	if err := z.SetSOA(soa, defaultTTL); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].TTL == nil {
			list[i].ttl = defaultTTL
		}
	}
	return z, z.appendAll(list)
}

// arrange checks the first records of a zone, and gives them the order and TTLs that they
// would get if someone added them one by one: by name, and with one TTL for a name and type.
func (z *Zone) arrange(records []Record) ([]record, error) {
	names := map[string]int{strings.ToLower(z.name): 0} // the order; the zone itself is first
	types := map[nameType]int{}
	ttls := map[nameType]*uint32{} // the last one that was given
	seen := map[string]bool{}
	var list []record
	for i, r := range records {
		rec, err := z.check(r, record{})
		if err != nil {
			return nil, err
		}
		content, set := rec.content(), nameTypeOf(rec)
		if seen[content] {
			return nil, errRecordExists()
		}
		seen[content] = true
		if _, ok := names[set.name]; !ok {
			names[set.name] = i + 1
		}
		if _, ok := types[set]; !ok {
			types[set] = i
		}
		ttls[set] = cmp.Or(rec.TTL, ttls[set])
		list = append(list, rec)
	}
	for i := range list {
		if ttl := ttls[nameTypeOf(list[i])]; ttl != nil {
			list[i].TTL, list[i].ttl = ttl, *ttl
		}
	}
	slices.SortStableFunc(list, func(a, b record) int {
		x, y := nameTypeOf(a), nameTypeOf(b)
		return cmp.Or(cmp.Compare(names[x.name], names[y.name]), cmp.Compare(types[x], types[y]))
	})
	return list, nil
}

// Update applies change to a zone. A changed text gets a new serial and
// replaces the file, once named-checkzone accepts it.
func (s *Zones) Update(ctx context.Context, name string, change func(*Zone) error) (*Zone, error) {
	unlock, err := s.lock(ctx, name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	old, z, err := s.load(name)
	if err != nil {
		return nil, err
	}
	locks, err := s.recordLocks(z.Name())
	if err != nil {
		return nil, err
	}
	before := z.lockedSets(locks)
	prior := *z
	prior.records = slices.Clone(z.records)
	if err := change(z); err != nil {
		return nil, err
	}
	if join(z.entries) == old.Text {
		z.unchanged = true
		return z, nil
	}
	// Checked here, so that no kind of change can get around a lock.
	if err := z.checkLocked(locks, before, "Unlock them first."); err != nil {
		return nil, err
	}
	if err := z.setSerial(s.nextSerial(z.SOA().Serial)); err != nil {
		return nil, err
	}
	tmp, err := s.writeChecked(ctx, z.Name(), filepath.Dir(old.Path), z, old.Access())
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp) // it is gone already if all goes well
	// After named-checkzone, so that users confirm only what would work.
	if err := s.checkGuardrails(ctx, &prior, z); err != nil {
		return nil, err
	}
	// The locked records are as before, so this holds even if the file is not replaced. It
	// takes in what someone has changed in them by hand.
	if len(locks) > 0 {
		if err := s.saveRecordLocks(z.Name(), z.noted(locks)); err != nil {
			return nil, err
		}
	}
	if err := s.StateDir.Replace(z.Name(), old, tmp); err != nil {
		return nil, err
	}
	return z, nil
}

// Unchanged reports whether Update left the file of the zone as it was, so that named has
// nothing new to read.
func (z *Zone) Unchanged() bool { return z.unchanged }

// Delete removes a zone from named.conf, then its file, which stays in the
// backups. It returns the zone as it was.
func (s *Zones) Delete(ctx context.Context, name string) (*Zone, error) {
	return s.remove(ctx, name, func(z *Zone) error {
		if err := s.refuseIfLocked(z.Name()); err != nil {
			return err
		}
		return s.checkGuardrails(ctx, z, nil)
	})
}

// remove deletes a zone if may allows it.
func (s *Zones) remove(
	ctx context.Context, name string, may func(*Zone) error,
) (*Zone, error) {
	unlock, err := s.lock(ctx, name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	old, z, err := s.load(name)
	if err != nil {
		return nil, err
	}
	if err := may(z); err != nil {
		return nil, err
	}
	unlockConf, err := s.StateDir.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlockConf()
	statement, err := s.Conf.RemoveZone(ctx, z.Name())
	if err != nil {
		return nil, err
	}
	defer statement.Discard()
	stamp, err := s.StateDir.Backup(z.Name(), old)
	if err != nil {
		return nil, err
	}
	commit := func() error { return statement.Commit(ctx) }
	revert := func() error { return statement.Revert(ctx) }
	if err := commitRemoval(commit, revert, s.File(z.Name())); err != nil {
		// The history must not list a change that did not happen.
		_ = os.Remove(s.StateDir.BackupPath(z.Name(), stamp))
		return nil, err
	}
	// The zone is gone. Without the mark, the history only calls this a change, and the other
	// servers of a cluster keep the zone.
	if err := s.StateDir.MarkDeletion(z.Name(), stamp); err != nil {
		slog.Warn("cannot note the deletion of a zone", "zone", z.Name(), "error", err)
	}
	return z, nil
}

// commitRemoval takes a zone out of named.conf and removes its file, or neither.
func commitRemoval(commit, revert func() error, file string) error {
	if err := commit(); err != nil {
		return err
	}
	err := os.Remove(file)
	if err == nil {
		return nil
	}
	if left := revert(); left != nil {
		// %v, not %w: the API does not log an error that wraps a refusal.
		return fmt.Errorf("%v; cannot put the zone back into named.conf: %w", err, left)
	}
	return err
}

// CheckDelete returns why Delete would refuse a zone, and changes nothing.
func (s *Zones) CheckDelete(ctx context.Context, name string) error {
	unlock, err := s.lock(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	_, z, err := s.load(name)
	if err != nil {
		return err
	}
	if err := s.refuseIfLocked(z.Name()); err != nil {
		return err
	}
	unlockConf, err := s.StateDir.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlockConf()
	statement, err := s.Conf.RemoveZone(ctx, z.Name())
	if err != nil {
		return err
	}
	statement.Discard()
	return nil
}

// writeChecked writes the zone to a temporary file in dir, ready to rename, if
// named-checkzone accepts it. The caller renames or removes it.
func (s *Zones) writeChecked(
	ctx context.Context, zone, dir string, z *Zone, set safefile.Access,
) (path string, err error) {
	tmp, err := safefile.Temp(dir, join(z.entries), set)
	if err != nil {
		return "", err
	}
	if _, err := s.Checkzone.Check(ctx, zone, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

func (s *Zones) time() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// nextSerial returns a serial that secondaries take for newer: serials wrap, so
// newer means less than half the circle ahead (RFC 1982).
func (s *Zones) nextSerial(old uint32) uint32 {
	if s.Serial == SerialDate {
		y, m, d := s.time().Date()
		if today := uint32(y*1000000 + int(m)*10000 + d*100); int32(today-old) > 0 {
			return today
		}
	}
	return max(old+1, 1)
}

func (z *Zone) setSerial(serial uint32) error {
	soa := z.SOA()
	soa.Serial = serial
	return z.SetSOA(soa, z.defaultTTL)
}
