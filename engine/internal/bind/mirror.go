package bind

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrEdited means that the file of a zone has changes that Mirror and Discard must not lose.
var ErrEdited = errors.New("the zone has changes that are not applied")

// Content is a zone as another server of a cluster has it.
type Content struct {
	SOA        SOA // the file gets its serial, or a newer one
	DefaultTTL uint32
	Records    []Record // all but the SOA record
}

// Expect says whether the file of a zone is as the last apply left it, so that a change made
// on another server may replace it.
type Expect func(*Zone) bool

// Mirror makes the file of an existing zone hold want, and keeps the lines of what stays.
// Locks and guardrails do not stop it, as the server that made the change checked them.
func (s *Zones) Mirror(
	ctx context.Context, name string, want Content, expect Expect,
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
	if !expect(z) {
		return nil, ErrEdited
	}
	if err := z.become(want); err != nil {
		return nil, err
	}
	if join(z.entries) == old.Text {
		return z, nil
	}
	tmp, err := s.writeChecked(ctx, z.Name(), filepath.Dir(old.Path), z, old.Access())
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp) // it is gone already if all goes well
	return z, s.StateDir.Replace(z.Name(), old, tmp)
}

// Adopt creates a zone that another server of a cluster has, with its serial, or a newer one
// if an earlier zone of the name had a newer one.
func (s *Zones) Adopt(ctx context.Context, name string, want Content) (*Zone, error) {
	zone, err := zoneName(name)
	if err != nil {
		return nil, err
	}
	z, err := newZone(zone+".", want.SOA, want.DefaultTTL, want.Records)
	if err != nil {
		return nil, err
	}
	next := func() (uint32, error) {
		highest, err := s.highestSerial(zone, 0)
		if int32(want.SOA.Serial-highest) > 0 {
			return want.SOA.Serial, err
		}
		return highest + 1, err
	}
	if err := s.createZone(ctx, zone, z, next); err != nil {
		return nil, err
	}
	return z, nil
}

// Discard deletes a zone that another server of a cluster has deleted, and its locks. Those
// do not stop it: the server that deleted the zone had seen them.
func (s *Zones) Discard(ctx context.Context, name string, expect Expect) error {
	z, err := s.remove(ctx, name, func(z *Zone) error {
		if !expect(z) {
			return ErrEdited
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.saveRecordLocks(z.Name(), nil)
}

// become changes the records, SOA values and default TTL to those of want, with its serial or
// one that secondaries take for newer than the one of z.
func (z *Zone) become(want Content) error {
	was, before := z.SOA().Serial, join(z.entries)
	if err := z.SetRecords(want.Records); err != nil {
		return err
	}
	soa := want.SOA
	soa.Serial = was
	if err := z.SetSOA(soa, want.DefaultTTL); err != nil {
		return err
	}
	serial := want.SOA.Serial
	if int32(serial-was) <= 0 {
		if join(z.entries) == before {
			return nil
		}
		serial = was + 1
	}
	return z.setSerial(serial)
}

// SetRecords makes the zone have exactly records, but for the SOA record. It leaves the
// names and types that have them already, with their comments. Where very many change in a
// large zone, their lines go to the end of the file.
func (z *Zone) SetRecords(records []Record) error {
	have, want := groupRecords(z.Records("", "")), groupRecords(records)
	changed := differingSets(have, want)
	if len(changed) == 0 {
		return nil
	}
	// The sizes before and after, as a small zone can become large.
	if len(changed)*(len(z.records)+len(records)) > bulkWork {
		if err := z.replaceSets(changed, want); !errors.Is(err, errUnsure) {
			return err
		}
	}
	_, err := z.apply(changesTo(have, want, changed))
	return err
}

// differingSets returns the names and types whose records in have are not those in want.
func differingSets(have, want map[nameType][]Record) map[nameType]bool {
	changed := map[nameType]bool{}
	for key := range have {
		if !sameRecords(have[key], want[key]) {
			changed[key] = true
		}
	}
	for key := range want {
		if have[key] == nil {
			changed[key] = true
		}
	}
	return changed
}

// changesTo returns the changes that make the sets in changed, which have has now, like
// those of want.
func changesTo(have, want map[nameType][]Record, changed map[nameType]bool) []Change {
	var changes []Change
	for _, key := range sortedKeys(have) {
		if _, ok := want[key]; !ok {
			for _, r := range have[key] {
				changes = append(changes, Change{Action: "delete", ID: r.ID})
			}
		}
	}
	for _, key := range sortedKeys(want) {
		if changed[key] {
			changes = append(changes, Change{Action: "upsert", Records: want[key]})
		}
	}
	return changes
}

// setKey is the name, relative to the zone and in lower case, and the type of a record.
func setKey(r Record) nameType {
	return nameType{name: strings.ToLower(r.Name), rrtype: r.Type}
}

func groupRecords(records []Record) map[nameType][]Record {
	groups := map[nameType][]Record{}
	for _, r := range records {
		groups[setKey(r)] = append(groups[setKey(r)], r)
	}
	return groups
}

func sortedKeys(groups map[nameType][]Record) []nameType {
	return slices.SortedFunc(maps.Keys(groups), func(a, b nameType) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.rrtype, b.rrtype))
	})
}

// sameRecords reports whether two sets of one name and type have the same data and TTLs.
func sameRecords(a, b []Record) bool {
	text := func(records []Record) []string {
		list := make([]string, len(records))
		for i, r := range records {
			r.Name = "" // the sets are of one name, however it is spelled
			list[i] = r.String()
		}
		slices.Sort(list)
		return list
	}
	return slices.Equal(text(a), text(b))
}
