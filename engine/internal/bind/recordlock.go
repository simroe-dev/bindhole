package bind

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// RecordLock keeps the records of one name and type as they are, for those that
// would cause an outage if someone changed them by mistake.
type RecordLock struct {
	Name    string `json:"name"` // without the zone, "@" for the zone itself
	Type    string `json:"type"`
	Comment string `json:"comment,omitempty"` // tells those whom it stops why
}

const maxLockComment = 256 // as in Route 53

// Covers reports whether r is one of the records that l keeps.
func (l RecordLock) Covers(r Record) bool {
	return l.Type == r.Type && strings.EqualFold(l.Name, r.Name)
}

// sameRecords tells a second lock for the same records from a new one.
func (l RecordLock) sameRecords(other RecordLock) bool {
	return l.Name == other.Name && l.Type == other.Type
}

// checkRecordLock spells a lock as it is stored, so that it is found again.
func (z *Zone) checkRecordLock(l RecordLock) (RecordLock, error) {
	full, err := checkOwner(l.Name, z.name)
	if err != nil {
		return RecordLock{}, refuse(InvalidRecord, "Wrong name: %v.", err)
	}
	l.Name = strings.ToLower(relative(full, z.name))
	l.Type = strings.ToUpper(l.Type)
	if fields[l.Type] == nil || l.Type == "SOA" {
		return RecordLock{}, refuse(InvalidRecord, "bindhole cannot lock records of the type %q.", l.Type)
	}
	if len(l.Comment) > maxLockComment || strings.ContainsFunc(l.Comment, unicode.IsControl) {
		return RecordLock{}, refuse(InvalidRecord,
			"A comment is one line of up to %d bytes.", maxLockComment)
	}
	return l, nil
}

// RecordLocks returns the locks of a zone, sorted by name and type.
func (s *Zones) RecordLocks(z *Zone) ([]RecordLock, error) {
	return s.StateDir.recordLocks(z.Name())
}

// LockRecords locks the records of a name and type, which need not have any yet:
// then nobody can add some.
func (s *Zones) LockRecords(ctx context.Context, zone string, want RecordLock) (RecordLock, error) {
	unlock, err := s.StateDir.lock(ctx)
	if err != nil {
		return RecordLock{}, err
	}
	defer unlock()
	_, z, err := s.load(zone)
	if err != nil {
		return RecordLock{}, err
	}
	l, err := z.checkRecordLock(want)
	if err != nil {
		return RecordLock{}, err
	}
	locks, err := s.StateDir.recordLocks(z.Name())
	if err != nil {
		return RecordLock{}, err
	}
	if slices.ContainsFunc(locks, l.sameRecords) {
		return RecordLock{}, refuse(LockExists,
			"The %s records of %s are locked already.", l.Type, l.Name)
	}
	locks = append(locks, l)
	slices.SortFunc(locks, func(a, b RecordLock) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Type, b.Type))
	})
	return l, s.StateDir.saveRecordLocks(z.Name(), locks)
}

// UnlockRecords allows changes of the records of a name and type again.
func (s *Zones) UnlockRecords(ctx context.Context, zone string, which RecordLock) error {
	unlock, err := s.StateDir.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	_, z, err := s.load(zone)
	if err != nil {
		return err
	}
	l, err := z.checkRecordLock(which)
	if err != nil {
		return err
	}
	locks, err := s.StateDir.recordLocks(z.Name())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(locks, l.sameRecords)
	if i < 0 {
		return refuse(LockNotFound, "The %s records of %s are not locked.", l.Type, l.Name)
	}
	return s.StateDir.saveRecordLocks(z.Name(), slices.Delete(locks, i, i+1))
}

// lockedSets describes what each lock keeps, TTLs included, to notice an edit
// that changes it however it came about.
func (z *Zone) lockedSets(locks []RecordLock) []string {
	sets := make([]string, len(locks))
	for i, l := range locks {
		var lines []string
		for _, rec := range z.records {
			if l.Covers(rec.Record) {
				lines = append(lines, rec.content()+" "+strconv.FormatUint(uint64(rec.ttl), 10))
			}
		}
		slices.Sort(lines) // records may move in the file
		sets[i] = strings.Join(lines, "\n")
	}
	return sets
}

// checkLocked refuses an edit of a locked record; before is what lockedSets gave
// ahead of the edit.
func (z *Zone) checkLocked(locks []RecordLock, before []string) error {
	var changed []RecordLock
	for i, set := range z.lockedSets(locks) {
		if set != before[i] {
			changed = append(changed, locks[i])
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return refuse(RecordLocked, "This would change locked records: %s. Unlock them first.",
		lockNames(changed))
}

// lockNames lists locks for a user, like "www A, @ MX (ask the mail team)".
func lockNames(locks []RecordLock) string {
	names := make([]string, len(locks))
	for i, l := range locks {
		names[i] = l.Name + " " + l.Type
		if l.Comment != "" {
			names[i] += " (" + l.Comment + ")"
		}
	}
	return strings.Join(names, ", ")
}

// refuseIfLocked keeps a zone with locks from being deleted as a whole.
func (s *Zones) refuseIfLocked(zone string) error {
	locks, err := s.StateDir.recordLocks(zone)
	if err != nil || len(locks) == 0 {
		return err
	}
	return refuse(RecordLocked, "The zone %s has locks: %s. Unlock them first.",
		zone, lockNames(locks))
}

// locksPath is apart from the zone file, so that a restore of an old version
// cannot bring back or remove a lock.
func (d StateDir) locksPath(zone string) string {
	return filepath.Join(d.Dir, "locks", zone+".json")
}

func (d StateDir) recordLocks(zone string) ([]RecordLock, error) {
	path := d.locksPath(zone)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the locks of %s: %w", zone, err)
	}
	var locks []RecordLock
	if err := json.Unmarshal(data, &locks); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return locks, nil
}

// saveRecordLocks leaves no file behind for a zone without locks.
func (d StateDir) saveRecordLocks(zone string, locks []RecordLock) error {
	path := d.locksPath(zone)
	if len(locks) == 0 {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := json.MarshalIndent(locks, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := writeTemp(dir, string(data)+"\n")
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp) // a leftover temporary file does no harm
		return err
	}
	return SyncDir(dir)
}
