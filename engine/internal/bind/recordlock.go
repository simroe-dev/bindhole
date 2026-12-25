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

	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/statedir"
)

// RecordLock keeps the records of one name and type as they are, for those that
// would cause an outage if someone changed them by mistake.
type RecordLock struct {
	Name    string `json:"name"` // without the zone, "@" for the zone itself
	Type    string `json:"type"`
	Comment string `json:"comment,omitempty"` // tells those whom it stops why
}

const maxLockComment = 256 // as in Route 53

// storedLock is a lock as it is kept, with the records that it held when bindhole last saw
// them: what a restore over a zone file that bindhole cannot read is held against. Locks of
// bindhole 1.3.1 and older have none.
type storedLock struct {
	RecordLock
	Kept *lockedSet `json:"kept,omitempty"`
}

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
		return RecordLock{}, refusal.New(refusal.InvalidRecord, "Wrong name: %v.", err)
	}
	l.Name = strings.ToLower(relative(full, z.name))
	l.Type = strings.ToUpper(l.Type)
	if fields[l.Type] == nil || l.Type == "SOA" {
		return RecordLock{}, refusal.New(refusal.InvalidRecord, "bindhole cannot lock records of the type %q.", l.Type)
	}
	if len(l.Comment) > maxLockComment || strings.ContainsFunc(l.Comment, unicode.IsControl) {
		return RecordLock{}, refusal.New(refusal.InvalidRecord,
			"A comment is one line of up to %d bytes.", maxLockComment)
	}
	return l, nil
}

// RecordLocks returns the locks of a zone, sorted by name and type.
func (s *Zones) RecordLocks(z *Zone) ([]RecordLock, error) {
	return s.recordLocks(z.Name())
}

// LockRecords locks the records of a name and type, which need not have any yet:
// then nobody can add some.
func (s *Zones) LockRecords(ctx context.Context, zone string, want RecordLock) (RecordLock, error) {
	unlock, err := s.lock(ctx, zone)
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
	locks, err := s.recordLocks(z.Name())
	if err != nil {
		return RecordLock{}, err
	}
	if slices.ContainsFunc(locks, l.sameRecords) {
		return RecordLock{}, refusal.New(refusal.LockExists,
			"The %s records of %s are locked already.", l.Type, l.Name)
	}
	locks = append(locks, l)
	slices.SortFunc(locks, compareLocks)
	return l, s.saveRecordLocks(z.Name(), z.noted(locks))
}

// UnlockRecords allows changes of the records of a name and type again.
func (s *Zones) UnlockRecords(ctx context.Context, zone string, which RecordLock) error {
	unlock, err := s.lock(ctx, zone)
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
	locks, err := s.recordLocks(z.Name())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(locks, l.sameRecords)
	if i < 0 {
		return refusal.New(refusal.LockNotFound, "The %s records of %s are not locked.", l.Type, l.Name)
	}
	return s.saveRecordLocks(z.Name(), z.noted(slices.Delete(locks, i, i+1)))
}

// SetRecordLocks replaces the locks of a zone by those that the servers of a cluster keep.
func (s *Zones) SetRecordLocks(ctx context.Context, name string, locks []RecordLock) error {
	unlock, err := s.lock(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	_, z, err := s.load(name)
	if err != nil {
		return err
	}
	checked := make([]RecordLock, len(locks))
	for i, l := range locks {
		if checked[i], err = z.checkRecordLock(l); err != nil {
			return err
		}
	}
	slices.SortFunc(checked, compareLocks)
	return s.saveRecordLocks(z.Name(), z.noted(checked))
}

// NoteLockedRecords notes the records of locks that have none noted. Those of a zone file that
// bindhole cannot read wait for a later start.
func (s *Zones) NoteLockedRecords(ctx context.Context) error {
	files, err := os.ReadDir(filepath.Join(s.StateDir.Path, "locks"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("look for locks: %w", err)
	}
	var failed []error
	for _, file := range files {
		if zone, ok := strings.CutSuffix(file.Name(), ".json"); ok {
			failed = append(failed, s.noteLocked(ctx, zone))
		}
	}
	return errors.Join(failed...)
}

func (s *Zones) noteLocked(ctx context.Context, zone string) error {
	unlock, err := s.lock(ctx, zone)
	if err != nil {
		return err
	}
	defer unlock()
	stored, err := s.storedLocks(zone)
	unnoted := func(l storedLock) bool { return l.Kept == nil }
	if err != nil || !slices.ContainsFunc(stored, unnoted) {
		return err
	}
	_, z, err := s.load(zone)
	if _, refused := errors.AsType[*refusal.Error](err); refused {
		return nil // the zone is gone, or bindhole cannot read it
	}
	if err != nil {
		return err
	}
	return s.saveRecordLocks(z.Name(), z.noted(locksOf(stored)))
}

// compareLocks orders locks as they are kept, by name and type.
func compareLocks(a, b RecordLock) int {
	return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Type, b.Type))
}

// lockedSet is what one lock keeps.
type lockedSet struct {
	Records string `json:"records"`        // with their TTLs
	Away    bool   `json:"away,omitempty"` // a delegation has named refer clients elsewhere
}

// lockedSets describes what each lock keeps, to notice an edit that changes it
// however it came about.
func (z *Zone) lockedSets(locks []RecordLock) []lockedSet {
	sets := make([]lockedSet, len(locks))
	delegated := z.delegations()
	for i, l := range locks {
		var lines []string
		for _, rec := range z.records {
			if l.Covers(rec.Record) {
				lines = append(lines, rec.content()+" "+strconv.FormatUint(uint64(rec.ttl), 10))
			}
		}
		slices.Sort(lines) // records may move in the file
		sets[i].Records = strings.Join(lines, "\n")
		sets[i].Away = slices.ContainsFunc(delegated, l.delegatedAwayBy(z.name))
	}
	return sets
}

// noted gives locks the records that they hold in z, to be stored with them.
func (z *Zone) noted(locks []RecordLock) []storedLock {
	sets := z.lockedSets(locks)
	stored := make([]storedLock, len(locks))
	for i, l := range locks {
		stored[i] = storedLock{RecordLock: l, Kept: &sets[i]}
	}
	return stored
}

func locksOf(stored []storedLock) []RecordLock {
	locks := make([]RecordLock, len(stored))
	for i, l := range stored {
		locks[i] = l.RecordLock
	}
	return locks
}

// delegations returns the names below the zone's own that have NS records.
func (z *Zone) delegations() []string {
	var names []string
	for _, rec := range z.records {
		if rec.Type == "NS" && !strings.EqualFold(rec.name, z.name) {
			names = append(names, strings.ToLower(rec.name))
		}
	}
	return names
}

// delegatedAwayBy tells whether a delegation at a name takes what l keeps out of zone.
func (l RecordLock) delegatedAwayBy(zone string) func(string) bool {
	name := strings.ToLower(zone)
	if l.Name != "@" {
		name = strings.ToLower(l.Name) + "." + name
	}
	return func(at string) bool {
		// NS and DS records at the delegation itself stay in this zone.
		same := name == at && l.Type != "NS" && l.Type != "DS"
		return same || strings.HasSuffix(name, "."+at)
	}
}

// checkLocked refuses an edit of a locked record; before is what lockedSets gave
// ahead of the edit, and remedy tells the user what to do.
func (z *Zone) checkLocked(locks []RecordLock, before []lockedSet, remedy string) error {
	var changed, delegated []RecordLock
	for i, set := range z.lockedSets(locks) {
		switch {
		case set.Records != before[i].Records:
			changed = append(changed, locks[i])
		case set.Away && !before[i].Away:
			delegated = append(delegated, locks[i])
		}
	}
	if len(changed) > 0 {
		return refusal.New(refusal.RecordLocked, "This would change locked records: %s. %s",
			lockNames(changed), remedy)
	}
	if len(delegated) > 0 {
		return refusal.New(refusal.RecordLocked,
			"This would delegate locked names to other name servers: %s. %s",
			lockNames(delegated), remedy)
	}
	return nil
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
	locks, err := s.recordLocks(zone)
	if err != nil || len(locks) == 0 {
		return err
	}
	return refusal.New(refusal.RecordLocked, "The zone %s has locks: %s. Unlock them first.",
		zone, lockNames(locks))
}

// locksPath is apart from the zone file, so that a restore of an old version
// cannot bring back or remove a lock.
func (s *Zones) locksPath(zone string) string {
	return filepath.Join(s.StateDir.Path, "locks", zone+".json")
}

func (s *Zones) recordLocks(zone string) ([]RecordLock, error) {
	stored, err := s.storedLocks(zone)
	if len(stored) == 0 {
		return nil, err
	}
	return locksOf(stored), nil
}

func (s *Zones) storedLocks(zone string) ([]storedLock, error) {
	path := s.locksPath(zone)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the locks of %s: %w", zone, err)
	}
	var locks []storedLock
	if err := json.Unmarshal(data, &locks); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return locks, nil
}

// saveRecordLocks leaves no file behind for a zone without locks.
func (s *Zones) saveRecordLocks(zone string, locks []storedLock) error {
	path := s.locksPath(zone)
	if len(locks) == 0 {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return statedir.WriteJSON(path, locks)
}
