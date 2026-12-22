package bind

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"time"
)

// Version is an earlier state of a zone: how it was until a change.
type Version struct {
	ID       string    `json:"id"`       // the stamp of the backup that holds it
	Replaced time.Time `json:"replaced"` // when the change came
	Serial   uint32    `json:"serial"`
	Added    []Record  `json:"added"`    // by that change
	Removed  []Record  `json:"removed"`  // by that change
	Settings bool      `json:"settings"` // the change was to the SOA or the default TTL, too
}

// snapshot is a zone as a backup has it.
type snapshot struct {
	stamp string
	zone  *Zone
}

// History is what a zone was before its changes.
type History struct {
	Deleted  bool      `json:"deleted"`  // the zone is gone, but can be restored
	Versions []Version `json:"versions"` // the newest first
}

// History returns the earlier versions of a zone. A deleted zone has them, too.
func (s *Zones) History(name string) (History, error) {
	notFound := refuse(ZoneNotFound, "There is no zone %q.", name)
	zone, err := zoneName(name)
	if err != nil {
		return History{}, notFound
	}
	next, exists, err := s.current(zone) // nil if the zone has been deleted
	if err != nil {
		return History{}, err
	}
	old, err := s.snapshots(zone)
	if err != nil {
		return History{}, err
	}
	if !exists && len(old) == 0 {
		return History{}, notFound
	}
	h := History{Deleted: !exists, Versions: []Version{}}
	for _, snap := range slices.Backward(old) {
		h.Versions = append(h.Versions, versionOf(snap, next))
		next = snap.zone
	}
	return h, nil
}

// Deleted returns the names of the zones that are gone but have earlier
// versions, sorted.
func (s *Zones) Deleted() ([]string, error) {
	present, err := s.List()
	if err != nil {
		return nil, err
	}
	all, err := s.StateDir.stamps()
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

// Restore brings back an earlier version of a zone, even of a deleted one, with
// a new serial.
func (s *Zones) Restore(ctx context.Context, name, id string) (*Zone, error) {
	zone, err := zoneName(name)
	if err != nil {
		return nil, refuse(ZoneNotFound, "There is no zone %q.", name)
	}
	old, err := s.version(zone, id)
	if err != nil {
		return nil, err
	}
	z, err := s.Update(ctx, zone, putBack(old))
	if refused, ok := errors.AsType[*Error](err); ok && refused.Key == ZoneNotFound {
		return s.revive(ctx, zone, old)
	}
	return z, err
}

// putBack keeps the current serial, so that Update counts on from it.
func putBack(old *Zone) func(*Zone) error {
	return func(z *Zone) error {
		serial := z.SOA().Serial
		*z = *old
		return z.setSerial(serial)
	}
}

// revive gives a deleted zone a serial newer than any a secondary may have.
func (s *Zones) revive(ctx context.Context, zone string, old *Zone) (*Zone, error) {
	all, err := s.snapshots(zone)
	if err != nil {
		return nil, err
	}
	var highest uint32 // not always the last one: the zone may have been created anew
	for _, snap := range all {
		highest = max(highest, snap.zone.SOA().Serial)
	}
	if err := old.setSerial(s.nextSerial(highest)); err != nil {
		return nil, err
	}
	if err := s.createZone(ctx, zone, old); err != nil {
		return nil, err
	}
	return old, nil
}

func (s *Zones) current(zone string) (*Zone, bool, error) {
	_, z, err := s.load(zone)
	if refused, ok := errors.AsType[*Error](err); ok && refused.Key == ZoneNotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return z, true, nil
}

// snapshots returns a zone's backups, oldest first.
func (s *Zones) snapshots(zone string) ([]snapshot, error) {
	all, err := s.StateDir.stamps()
	if err != nil {
		return nil, err
	}
	var list []snapshot
	for _, stamp := range all[zone] {
		z, ok, err := s.snapshot(zone, stamp)
		if err != nil {
			return nil, err
		}
		if ok {
			list = append(list, snapshot{stamp, z})
		}
	}
	return list, nil
}

// snapshot skips backups that are no zone file: a file of named.conf can have
// the name of a zone.
func (s *Zones) snapshot(zone, stamp string) (*Zone, bool, error) {
	text, err := os.ReadFile(s.StateDir.backupPath(zone, stamp))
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
	missing := refuse(VersionNotFound, "There is no such version of the zone %q.", zone)
	if _, ok := parseStamp(id); !ok { // or the ID could name another file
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
	replaced, _ := parseStamp(snap.stamp) // stamps has checked it
	v := Version{ID: snap.stamp, Replaced: replaced, Serial: snap.zone.SOA().Serial}
	if next == nil {
		v.Added, v.Removed = []Record{}, snap.zone.Records("", "")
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
