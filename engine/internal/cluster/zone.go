package cluster

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The keys of the registers of a zone, besides those of names and types.
const (
	lifeKey     = "zone"     // a Life
	settingsKey = "settings" // the SOA values, which this package does not read
)

// Name is a name and type of records, which change together.
type Name struct {
	Owner string // "@" for the zone itself
	Type  string
}

// MarshalText writes a name as "owner TYPE", so that it can be the key of a JSON object.
func (n Name) MarshalText() ([]byte, error) { return []byte(n.Owner + " " + n.Type), nil }

// UnmarshalText reads what MarshalText wrote.
func (n *Name) UnmarshalText(text []byte) error {
	owner, rrtype, ok := strings.Cut(string(text), " ")
	if !ok {
		return fmt.Errorf("%q is not a name and type", text)
	}
	n.Owner, n.Type = owner, rrtype
	return nil
}

func rrKey(n Name) string   { return "rr " + n.Owner + " " + n.Type }
func lockKey(n Name) string { return "lock " + n.Owner + " " + n.Type }

// What the keys of a zone hold, see Kind.
const (
	KindRecords  = "records"  // an RRSet
	KindLock     = "lock"     // a Lock
	KindSettings = "settings" // the SOA values
	KindZone     = "zone"     // a Life
	KindReplaced = "replaced" // the sets that a zone had before its server joined
)

// Kind says what a key of a zone holds, and of which records if of some.
func Kind(key string) (string, Name) {
	kind, rest, _ := strings.Cut(key, " ")
	owner, rrtype, _ := strings.Cut(rest, " ")
	switch kind {
	case "rr":
		return KindRecords, Name{Owner: owner, Type: rrtype}
	case "lock":
		return KindLock, Name{Owner: owner, Type: rrtype}
	}
	return kind, Name{} // the other keys are their kind
}

// RRSet is the records of a name and type.
type RRSet struct {
	Data [][]string `json:"data"` // of each record, sorted
	TTL  *uint32    `json:"ttl"`  // nil: the default TTL of the zone
}

// Life says whether a zone exists. Born is the write that created it: a write whose server
// had not seen that belongs to an earlier zone of the name.
type Life struct {
	Exists bool `json:"exists"`
	Born   Dot  `json:"born"`
}

// Lock keeps the records of a name and type as they are.
type Lock struct {
	Locked  bool   `json:"locked"`
	Comment string `json:"comment,omitempty"`
	Set     *RRSet `json:"set"`   // the records as they were locked, nil for none
	Since   Dot    `json:"since"` // the write that locked them
}

// Zone is what the registers of a zone make: what named serves.
type Zone struct {
	Exists   bool
	Deleted  bool // there was one
	Serial   uint32
	Settings json.RawMessage
	Sets     map[Name]RRSet
	Locks    map[Name]string // the comments of the active locks
	Shadowed []Loser         // written, but kept out by a rule
}

// Written is when what a name and type serves was written.
func (s *Space) Written(name Name) Stamp {
	stamp := s.Registers[rrKey(name)].Stamp
	if lock, ok := s.Registers[lockKey(name)]; ok && lock.Stamp.Compare(stamp) > 0 {
		return lock.Stamp
	}
	return stamp
}

// SettingsWritten is when the SOA values were written.
func (s *Space) SettingsWritten() Stamp { return s.Registers[settingsKey].Stamp }

// served is what a name and type serves, and the write that this comes from.
type served struct {
	set    RRSet
	locked bool
	source Register
}

// decode reads the value of a register; false if there is none or it is something else.
func decode[T any](r Register) (T, bool) {
	var v T
	err := json.Unmarshal(r.Value, &v)
	return v, err == nil
}

// Zone applies the rules to the registers. All servers with the same registers get the same
// zone.
func (s *Space) Zone() Zone {
	life, ok := decode[Life](s.Registers[lifeKey])
	if !ok {
		return Zone{}
	}
	if !s.alive(life) {
		return Zone{Deleted: true, Shadowed: s.unseenByDeletion(life)}
	}
	names := s.names(life)
	z := Zone{
		Exists: true,
		Serial: s.Base + uint32(s.VV.Sum()), // grows with every write, on all servers
		Sets:   map[Name]RRSet{},
		Locks:  map[Name]string{},
	}
	if r, ok := s.Registers[settingsKey]; ok && r.Knows(life.Born) {
		z.Settings = r.Value
	}
	sets := map[Name]served{}
	for _, n := range names {
		h, shadowed := s.serve(n, life, &z)
		if len(h.set.Data) > 0 {
			sets[n] = h
		}
		z.Shadowed = append(z.Shadowed, shadowed...)
	}
	z.Shadowed = append(z.Shadowed, keepCNAMEAlone(sets)...)
	for n, h := range sets {
		z.Sets[n] = h.set
	}
	return z
}

// alive reports whether the zone exists. A lock that the server that deleted the zone had not
// seen keeps it.
func (s *Space) alive(life Life) bool {
	if life.Exists {
		return true
	}
	deletion := s.Registers[lifeKey]
	for key, r := range s.Registers {
		if !strings.HasPrefix(key, "lock ") || !r.Knows(life.Born) {
			continue
		}
		if lock, ok := decode[Lock](r); ok && lock.Locked && !deletion.Knows(lock.Since) {
			return true
		}
	}
	return false
}

// unseenByDeletion are the records that the server that deleted the zone had not seen.
func (s *Space) unseenByDeletion(life Life) []Loser {
	deletion := s.Registers[lifeKey]
	var lost []Loser
	for _, key := range slices.Sorted(maps.Keys(s.Registers)) {
		r := s.Registers[key]
		if strings.HasPrefix(key, "rr ") && r.Knows(life.Born) && !deletion.Knows(r.Dot()) &&
			string(r.Value) != "null" {
			lost = append(lost, Loser{Key: key, Register: r})
		}
	}
	return lost
}

// names are those with records or locks in the zone as it is now, sorted.
func (s *Space) names(life Life) []Name {
	found := map[Name]bool{}
	for key, r := range s.Registers {
		kind, rest, ok := strings.Cut(key, " ")
		owner, rrtype, both := strings.Cut(rest, " ")
		if ok && both && (kind == "rr" || kind == "lock") && r.Knows(life.Born) {
			found[Name{owner, rrtype}] = true
		}
	}
	return slices.SortedFunc(maps.Keys(found), func(a, b Name) int {
		return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.Type, b.Type))
	})
}

// serve decides what n serves, notes its lock in z, and returns the write that a lock keeps
// out.
func (s *Space) serve(n Name, life Life, z *Zone) (served, []Loser) {
	r, hasSet := s.Registers[rrKey(n)]
	hasSet = hasSet && r.Knows(life.Born)
	var h served
	if hasSet {
		set, _ := decode[RRSet](r)
		h = served{set: set, source: r}
	}
	l, hasLock := s.Registers[lockKey(n)]
	lock, ok := decode[Lock](l)
	if !hasLock || !ok || !l.Knows(life.Born) {
		return h, nil
	}
	if lock.Locked {
		z.Locks[n] = lock.Comment
		h.locked = true
	}
	if hasSet && !lockWins(lock, l, r) {
		return h, nil
	}
	return fromLock(n, lock, l, h)
}

// lockWins reports whether a lock keeps out the records that r writes: its server had not
// seen the lock, and the lock still holds or came later.
func lockWins(lock Lock, l, r Register) bool {
	return !r.Knows(lock.Since) && (lock.Locked || r.Stamp.Compare(l.Stamp) < 0)
}

// fromLock serves the records of a lock instead of those of written, which may be empty.
func fromLock(n Name, lock Lock, l Register, written served) (served, []Loser) {
	h := served{locked: lock.Locked, source: l}
	if lock.Set != nil {
		h.set = *lock.Set
	}
	if written.source.Value == nil || sameSet(written.set, h.set) {
		return h, nil
	}
	return h, []Loser{{Key: rrKey(n), Register: written.source}}
}

// sameSet reports whether two sets have the same records and TTL.
func sameSet(a, b RRSet) bool {
	sameTTL := a.TTL == b.TTL || a.TTL != nil && b.TTL != nil && *a.TTL == *b.TTL
	return sameTTL && slices.EqualFunc(a.Data, b.Data, slices.Equal[[]string])
}

// keepCNAMEAlone removes the other side where a name has a CNAME and other records, as named
// loads no such zone, and returns what it removed.
func keepCNAMEAlone(sets map[Name]served) []Loser {
	var lost []Loser
	for _, cname := range slices.SortedFunc(maps.Keys(sets), func(a, b Name) int {
		return cmp.Compare(a.Owner, b.Owner)
	}) {
		if cname.Type != "CNAME" {
			continue
		}
		others := otherTypes(sets, cname.Owner)
		if len(others) == 0 {
			continue
		}
		best := slices.MaxFunc(others, func(a, b Name) int { return rank(sets[a], sets[b]) })
		if rank(sets[cname], sets[best]) < 0 {
			others = []Name{cname} // the others are better
		}
		for _, n := range others {
			lost = append(lost, Loser{Key: rrKey(n), Register: sets[n].source})
			delete(sets, n)
		}
	}
	return lost
}

// otherTypes are the names of owner that serve something besides a CNAME, sorted.
func otherTypes(sets map[Name]served, owner string) []Name {
	var others []Name
	for n := range sets {
		if n.Owner == owner && n.Type != "CNAME" {
			others = append(others, n)
		}
	}
	slices.SortFunc(others, func(a, b Name) int { return cmp.Compare(a.Type, b.Type) })
	return others
}

// rank prefers locked records, then the later write. The records of one write tie, and the
// CNAME stays then.
func rank(a, b served) int {
	locked := func(s served) int {
		if s.locked {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(locked(a), locked(b)), a.source.Stamp.Compare(b.source.Stamp))
}
