package bind

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/statedir"
)

// Version is an earlier state of a zone: how it was until a change.
type Version struct {
	ID       string    `json:"id"`       // the stamp of the backup that holds it
	Replaced time.Time `json:"replaced"` // when the change came
	Serial   uint32    `json:"serial"`
	Added    []Record  `json:"added"`    // by that change
	Removed  []Record  `json:"removed"`  // by that change
	Settings bool      `json:"settings"` // the change was to the SOA or the default TTL, too
	Deletion bool      `json:"deletion"` // the change deleted the zone
	// Unreadable says that bindhole cannot tell what changed, as it cannot read the result.
	Unreadable bool `json:"unreadable,omitempty"`
}

// snapshot is a zone as a backup has it.
type snapshot struct {
	stamp string
	zone  *Zone
}

// History is a page of what a zone was before its changes.
type History struct {
	Deleted  bool      `json:"deleted"`          // the zone is gone, but can be restored
	Broken   string    `json:"broken,omitempty"` // why bindhole cannot read the zone
	Versions []Version `json:"versions"`         // the newest first
	More     bool      `json:"more"`             // there are older versions
}

// Keeps the time and memory for a request the same, however many backups there are.
const historyPage = 50

// History returns the newest versions of a zone, or those older than the version
// before. A deleted zone has them, too.
func (s *Zones) History(name, before string) (History, error) {
	notFound := refusal.New(refusal.ZoneNotFound, "There is no zone %q.", name)
	zone, err := zoneName(name)
	if err != nil {
		return History{}, notFound
	}
	now, err := s.current(zone)
	if err != nil {
		return History{}, err
	}
	all, err := s.StateDir.Stamps()
	if err != nil {
		return History{}, err
	}
	stamps, next := all[zone], now.zone // next is nil if the zone has been deleted
	if before != "" {
		if next, err = s.version(zone, before); err != nil {
			return History{}, err
		}
		i, _ := slices.BinarySearch(stamps, before)
		stamps = stamps[:i]
	}
	h := History{Deleted: now.isGone(), Broken: now.broken, Versions: []Version{}}
	if err := s.addVersions(&h, zone, stamps, next); err != nil {
		return History{}, err
	}
	if h.Deleted && before == "" && len(h.Versions) == 0 {
		return History{}, notFound
	}
	return h, nil
}

// addVersions fills h from the newest stamp back. next is the zone after that one.
func (s *Zones) addVersions(h *History, zone string, stamps []string, next *Zone) error {
	for _, stamp := range slices.Backward(stamps) {
		z, ok, err := s.snapshot(zone, stamp)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if len(h.Versions) == historyPage {
			h.More = true
			break
		}
		v := versionOf(snapshot{stamp, z}, next)
		switch {
		case s.StateDir.IsDeletion(zone, stamp):
			v = versionOf(snapshot{stamp, z}, nil) // whatever was created later
		case next == nil && h.Broken != "":
			v.Removed, v.Deletion, v.Unreadable = []Record{}, false, true
		}
		h.Versions = append(h.Versions, v)
		next = z
	}
	return nil
}

// Deleted returns the names of the zones that are gone but have earlier
// versions, sorted.
func (s *Zones) Deleted() ([]string, error) {
	present, err := s.List()
	if err != nil {
		return nil, err
	}
	all, err := s.StateDir.Stamps()
	if err != nil {
		return nil, err
	}
	names := []string{}
	for name, stamps := range all {
		zone, err := zoneName(name)
		if err != nil || zone != name || slices.Contains(present, name) {
			continue
		}
		_, ok, err := s.snapshot(name, stamps[len(stamps)-1])
		if err != nil {
			return nil, err
		}
		if ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// DeletedSince reports whether bindhole itself has deleted the zone since t. A zone file that
// is gone for another reason, such as a disk that is not mounted, does not count.
func (s *Zones) DeletedSince(zone string, t time.Time) (bool, error) {
	marks, err := s.StateDir.StampsIn("deletions")
	if err != nil || len(marks[zone]) == 0 {
		return false, err
	}
	last, _ := statedir.ParseStamp(marks[zone][len(marks[zone])-1]) // stampsIn has checked it
	return last.After(t), nil
}

// Restore brings back an earlier version of a zone, even of a deleted one, with
// a new serial.
func (s *Zones) Restore(ctx context.Context, name, id string) (*Zone, error) {
	zone, err := zoneName(name)
	if err != nil {
		return nil, refusal.New(refusal.ZoneNotFound, "There is no zone %q.", name)
	}
	old, err := s.version(zone, id)
	if err != nil {
		return nil, err
	}
	z, err := s.Update(ctx, zone, putBack(old))
	refused, _ := errors.AsType[*refusal.Error](err)
	switch {
	case refused == nil:
		return z, err
	case refused.Key == refusal.ZoneNotFound:
		return s.revive(ctx, zone, old)
	case refused.Key == refusal.ZoneUnsupported:
		return s.repair(ctx, zone, old)
	}
	return nil, err
}

// repair puts old in the place of a zone file that bindhole cannot read, such as one with a
// mistake that someone made by hand. The file goes to the backups.
func (s *Zones) repair(ctx context.Context, zone string, old *Zone) (*Zone, error) {
	unlock, err := s.lock(ctx, zone)
	if err != nil {
		return nil, err
	}
	defer unlock()
	broken, err := s.readZone(zone)
	if err != nil {
		return nil, err
	}
	if err := checkJournal(s.File(zone), broken.Path); err != nil {
		return nil, err
	}
	if err := s.checkRepair(zone, old); err != nil {
		return nil, err
	}
	serial, err := s.serialAfterBackups(zone, 0)
	if err != nil {
		return nil, err
	}
	if err := old.setSerial(serial); err != nil {
		return nil, err
	}
	tmp, err := s.writeChecked(ctx, zone, filepath.Dir(broken.Path), old, broken.Access())
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp) // it is gone already if all goes well
	return old, s.StateDir.Replace(zone, broken, tmp)
}

// checkRepair holds the locks against the records noted with them, as bindhole cannot read the
// file that has these now.
func (s *Zones) checkRepair(zone string, old *Zone) error {
	stored, err := s.storedLocks(zone)
	if err != nil || len(stored) == 0 {
		return err
	}
	locks := locksOf(stored)
	before, err := s.newestSets(zone, old, locks)
	if err != nil {
		return err
	}
	for i, l := range stored {
		if l.Kept != nil {
			before[i] = *l.Kept
		}
	}
	return old.checkLocked(locks, before,
		"They cannot be unlocked while bindhole cannot read the zone file, so repair it by hand.")
}

// newestSets is what locks keep in the newest version of a zone that bindhole can read, for
// those that have nothing noted. Without such a version, they let old pass.
func (s *Zones) newestSets(zone string, old *Zone, locks []RecordLock) ([]lockedSet, error) {
	all, err := s.StateDir.Stamps()
	if err != nil {
		return nil, err
	}
	for _, stamp := range slices.Backward(all[zone]) {
		if last, ok, err := s.snapshot(zone, stamp); err != nil {
			return nil, err
		} else if ok {
			return last.lockedSets(locks), nil
		}
	}
	return old.lockedSets(locks), nil
}

// putBack keeps the current serial, so that Update counts on from it.
func putBack(old *Zone) func(*Zone) error {
	return func(z *Zone) error {
		serial := z.SOA().Serial
		*z = *old
		return z.setSerial(serial)
	}
}

// revive brings a deleted zone back.
func (s *Zones) revive(ctx context.Context, zone string, old *Zone) (*Zone, error) {
	if err := s.createZone(ctx, zone, old, s.after(zone, 0)); err != nil {
		return nil, err
	}
	return old, nil
}

// serialAfterBackups returns a serial newer than any that the zone had before, as
// a secondary may still have that one. highest is one known from elsewhere, or 0.
func (s *Zones) serialAfterBackups(zone string, highest uint32) (uint32, error) {
	highest, err := s.highestSerial(zone, highest)
	if err != nil {
		return 0, err
	}
	return s.nextSerial(highest), nil
}

// highestSerial returns highest, or the highest serial in the backups of a zone if that is
// more.
func (s *Zones) highestSerial(zone string, highest uint32) (uint32, error) {
	all, err := s.StateDir.Stamps()
	if err != nil {
		return 0, err
	}
	// Not only the last backup: the zone may have been created anew.
	for _, stamp := range all[zone] {
		serial, err := s.backupSerial(zone, stamp)
		if err != nil {
			return 0, err
		}
		highest = max(highest, serial)
	}
	return highest, nil
}

// backupSerial returns the serial of a backup of a zone, or 0 if it is no zone file. A
// backup never changes, so it is read once.
func (s *Zones) backupSerial(zone, stamp string) (uint32, error) {
	path := s.StateDir.BackupPath(zone, stamp)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return s.Cache.serial(path, fileIDOf(info), func() (uint32, error) {
		z, ok, err := s.snapshot(zone, stamp)
		if err != nil || !ok {
			return 0, err
		}
		return z.SOA().Serial, nil
	})
}

// present is what the history compares the last backup with: a zone, a reason why bindhole
// cannot read it, or neither if there is none.
type present struct {
	zone   *Zone
	broken string
}

func (p present) isGone() bool { return p.zone == nil && p.broken == "" }

func (s *Zones) current(zone string) (present, error) {
	_, z, err := s.load(zone)
	refused, _ := errors.AsType[*refusal.Error](err)
	switch {
	case refused == nil:
		return present{zone: z}, err
	case refused.Key == refusal.ZoneNotFound:
		return present{}, nil
	case refused.Key == refusal.ZoneUnsupported:
		return present{broken: refused.Message}, nil
	}
	return present{}, err
}

// snapshot skips backups that are no zone file: a file of named.conf can have
// the name of a zone.
func (s *Zones) snapshot(zone, stamp string) (*Zone, bool, error) {
	text, err := os.ReadFile(s.StateDir.BackupPath(zone, stamp))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	z, err := parseZone(zone+".", string(text))
	return z, err == nil, nil // the error only says that it is no zone file
}

func (s *Zones) version(zone, id string) (*Zone, error) {
	missing := refusal.New(refusal.VersionNotFound, "There is no such version of the zone %q.", zone)
	if _, ok := statedir.ParseStamp(id); !ok { // or the ID could name another file
		return nil, missing
	}
	z, ok, err := s.snapshot(zone, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, missing
	}
	return z, nil
}

// versionOf compares a snapshot with the state after it, nil after a deletion.
func versionOf(snap snapshot, next *Zone) Version {
	replaced, _ := statedir.ParseStamp(snap.stamp) // stamps has checked it
	v := Version{ID: snap.stamp, Replaced: replaced, Serial: snap.zone.SOA().Serial}
	if next == nil {
		v.Added, v.Removed, v.Deletion = []Record{}, snap.zone.Records("", ""), true
		return v
	}
	v.Added = without(next, snap.zone)
	v.Removed = without(snap.zone, next)
	before, after := snap.zone.SOA(), next.SOA()
	before.Serial, after.Serial = 0, 0
	v.Settings = before != after || snap.zone.defaultTTL != next.defaultTTL
	return v
}

// without returns z's records that other lacks, counting duplicates, but never
// the SOA.
func without(z, other *Zone) []Record {
	have := map[string]int{}
	for _, rec := range other.records {
		have[rec.identity()]++
	}
	list := []Record{}
	for _, rec := range z.records {
		if rec.Type == "SOA" {
			continue
		}
		if key := rec.identity(); have[key] > 0 {
			have[key]--
			continue
		}
		list = append(list, rec.Record)
	}
	return list
}

// identity is content plus the record's own TTL.
func (rec *record) identity() string {
	if rec.TTL == nil {
		return rec.content()
	}
	return rec.content() + " " + strconv.FormatUint(uint64(*rec.TTL), 10)
}
