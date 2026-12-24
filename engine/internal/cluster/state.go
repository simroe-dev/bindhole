// Package cluster keeps what the servers of a cluster share, and merges what each of them has
// written. Every server can write: the later write of a value wins, and the rules of zones
// decide what is served. The package does no I/O.
package cluster

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Conflicts and their dismissals are values in Global, so that all servers have them.
const (
	conflictPrefix  = "conflict "
	dismissedPrefix = "dismissed "
)

// State is all that the servers of a cluster share.
type State struct {
	Global *Space            `json:"global"`
	Zones  map[string]*Space `json:"zones"` // by name, in lower case
}

// Node is the shared state as one server has it, with the clock that stamps its writes.
type Node struct {
	State State
	clock *Clock
}

// NewNode returns the server id without any writes. now is its wall clock.
func NewNode(id NodeID, now func() time.Time) *Node {
	return &Node{
		State: State{Global: NewSpace(), Zones: map[string]*Space{}},
		clock: NewClock(id, now),
	}
}

// LoadNode returns the server id with a state that it had before; its writes follow all in it.
func LoadNode(id NodeID, state State, now func() time.Time) *Node {
	n := NewNode(id, now)
	if state.Global != nil {
		n.State.Global = state.Global
		n.observe(state.Global)
	}
	for zone, s := range state.Zones {
		n.State.Zones[zone] = s
		n.observe(s)
	}
	return n
}

// space returns the space of a zone, which is new if nobody has written the zone.
func (n *Node) space(zone string) *Space {
	s, ok := n.State.Zones[zone]
	if !ok {
		s = NewSpace()
		n.State.Zones[zone] = s
	}
	return s
}

// encode turns a value of this package or its caller into the form of a register. It panics
// for a value that cannot be written, as that is a bug.
func encode(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("encode a value of the cluster: %v", err))
	}
	return data
}

// nextDot is the write that s gets next from this server.
func (n *Node) nextDot(s *Space) Dot {
	return Dot{Node: n.clock.node, Seq: s.VV[n.clock.node] + 1}
}

// CreateZone writes a new zone. Its serials count from base, or from an earlier and higher
// base of the name.
func (n *Node) CreateZone(zone string, base uint32, settings any, sets map[Name]RRSet) {
	s := n.space(zone)
	s.Base = max(s.Base, base)
	values := setValues(sets)
	values[lifeKey] = encode(Life{Exists: true, Born: n.nextDot(s)})
	values[settingsKey] = encode(settings)
	s.Write(n.clock, values)
}

// DeleteZone writes that a zone is gone.
func (n *Node) DeleteZone(zone string) {
	s, ok := n.State.Zones[zone]
	if !ok {
		return
	}
	life, ok := decode[Life](s.Registers[lifeKey])
	if !ok {
		return
	}
	life.Exists = false
	s.Write(n.clock, map[string]json.RawMessage{lifeKey: encode(life)})
}

// SetSets writes records of a zone in one write. A set without records removes them.
func (n *Node) SetSets(zone string, sets map[Name]RRSet) {
	if len(sets) > 0 {
		n.space(zone).Write(n.clock, setValues(sets))
	}
}

func setValues(sets map[Name]RRSet) map[string]json.RawMessage {
	values := map[string]json.RawMessage{}
	for name, set := range sets {
		values[rrKey(name)] = json.RawMessage("null")
		if len(set.Data) > 0 {
			values[rrKey(name)] = encode(set)
		}
	}
	return values
}

// RaiseSerial makes the serials of a zone at least serial, such as that of its file.
func (n *Node) RaiseSerial(zone string, serial uint32) {
	s, ok := n.State.Zones[zone]
	if !ok {
		return
	}
	// Serials wrap: newer is less than half the circle ahead (RFC 1982).
	if writes := uint32(s.VV.Sum()); int32(serial-(s.Base+writes)) > 0 {
		s.Base = serial - writes
	}
}

// SetSettings writes the SOA values of a zone.
func (n *Node) SetSettings(zone string, settings any) {
	n.space(zone).Write(n.clock, map[string]json.RawMessage{settingsKey: encode(settings)})
}

// Lock keeps the records of name as they are served now.
func (n *Node) Lock(zone string, name Name, comment string) {
	s := n.space(zone)
	lock := Lock{Locked: true, Comment: comment, Since: n.nextDot(s)}
	if set, ok := s.Zone().Sets[name]; ok {
		lock.Set = &set
	}
	s.Write(n.clock, map[string]json.RawMessage{lockKey(name): encode(lock)})
}

// Unlock allows changes of the records of name again.
func (n *Node) Unlock(zone string, name Name) {
	s, ok := n.State.Zones[zone]
	if !ok {
		return
	}
	lock, ok := decode[Lock](s.Registers[lockKey(name)])
	if !ok {
		return
	}
	lock.Locked = false
	s.Write(n.clock, map[string]json.RawMessage{lockKey(name): encode(lock)})
}

// SetGlobal writes a value that is not of a zone, such as a password.
func (n *Node) SetGlobal(key string, value any) {
	n.State.Global.Write(n.clock, map[string]json.RawMessage{key: encode(value)})
}

// Merge adds what another server has written, and notes the writes that lost.
func (n *Node) Merge(remote State) {
	for _, zone := range slices.Sorted(maps.Keys(remote.Zones)) {
		n.observe(remote.Zones[zone])
		s := n.space(zone)
		losers := s.Merge(remote.Zones[zone])
		n.note(zone, append(losers, s.Zone().Shadowed...))
	}
	if remote.Global != nil {
		n.observe(remote.Global)
		n.note("", n.State.Global.Merge(remote.Global))
	}
}

// observe makes later writes of this server follow those of another.
func (n *Node) observe(s *Space) {
	for _, r := range s.Registers {
		n.clock.Observe(r.Stamp)
	}
}

// Conflict is a write that is not served: a concurrent one replaced it, or a rule keeps it out.
type Conflict struct {
	ID    string          `json:"-"`    // its key in Global
	Zone  string          `json:"zone"` // "" for what is not of a zone
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
	Node  NodeID          `json:"node"` // that wrote it
	Time  int64           `json:"time"` // when, in ms
}

// note records the losers that are not recorded yet, so that all servers list them.
func (n *Node) note(zone string, losers []Loser) {
	values := map[string]json.RawMessage{}
	for _, l := range losers {
		if strings.HasPrefix(l.Key, conflictPrefix) || strings.HasPrefix(l.Key, dismissedPrefix) {
			continue
		}
		dot := l.Register.Dot()
		id := fmt.Sprintf("%s%s %s %s %d", conflictPrefix, zone, l.Key, dot.Node, dot.Seq)
		if _, ok := n.State.Global.Registers[id]; !ok {
			values[id] = encode(Conflict{Zone: zone, Key: l.Key, Value: l.Register.Value,
				Node: dot.Node, Time: l.Register.Stamp.Time})
		}
	}
	n.State.Global.Write(n.clock, values)
}

// Conflicts lists those that nobody has dismissed, the oldest first.
func (n *Node) Conflicts() []Conflict {
	var list []Conflict
	for key, r := range n.State.Global.Registers {
		_, dismissed := n.State.Global.Registers[dismissedPrefix+key]
		if !strings.HasPrefix(key, conflictPrefix) || dismissed {
			continue
		}
		if c, ok := decode[Conflict](r); ok {
			c.ID = key
			list = append(list, c)
		}
	}
	slices.SortFunc(list, func(a, b Conflict) int {
		return cmp.Or(cmp.Compare(a.Time, b.Time), cmp.Compare(a.ID, b.ID))
	})
	return list
}

// Dismiss hides a conflict on all servers.
func (n *Node) Dismiss(id string) {
	n.SetGlobal(dismissedPrefix+id, true)
}

// Seen is what a server has of a space.
type Seen struct {
	VV   VV     `json:"vv"`
	Base uint32 `json:"base,omitempty"` // of the serial of a zone
}

// Digest says what a server has of each space, "" standing for Global.
type Digest map[string]Seen

// Digest returns what a server with s has seen.
func (s State) Digest() Digest {
	d := Digest{"": {VV: s.Global.VV.Join(nil)}}
	for zone, space := range s.Zones {
		d[zone] = Seen{VV: space.VV.Join(nil), Base: space.Base}
	}
	return d
}

// Lacking returns the spaces with writes that a server with the digest d lacks. Each comes
// whole, so that no write can be missed.
func (s State) Lacking(d Digest) State {
	missing := State{Zones: map[string]*Space{}}
	if !d[""].VV.Covers(s.Global.VV) {
		missing.Global = s.Global.Clone()
	}
	for zone, space := range s.Zones {
		if seen := d[zone]; !seen.VV.Covers(space.VV) || seen.Base < space.Base {
			missing.Zones[zone] = space.Clone()
		}
	}
	return missing
}
