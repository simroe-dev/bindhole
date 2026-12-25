package cluster

import (
	"encoding/json"
)

// Writer writes to a zone as a server whose files show only part of what the others have
// written. What it writes over without having seen it is listed as a conflict.
type Writer struct {
	node *Node
	zone string
	seen VV // besides the writes of the server itself
}

// Zone returns a Writer of a server that has seen all that the state has of the zone.
func (n *Node) Zone(zone string) Writer { return n.At(zone, n.space(zone).VV) }

// At returns a Writer of a server that has seen only seen of the zone.
func (n *Node) At(zone string, seen VV) Writer {
	return Writer{node: n, zone: zone, seen: seen}
}

// write records values as one write, and notes what it replaced unseen, and what a rule keeps
// out now because the server had not seen it.
func (w Writer) write(values map[string]json.RawMessage) {
	s := w.node.space(w.zone)
	own := VV{w.node.clock.node: s.VV[w.node.clock.node]}
	partial := !w.seen.Join(own).Covers(s.VV)
	_, losers := s.write(w.node.clock, w.seen, values)
	if partial {
		losers = append(losers, s.Zone().Shadowed...)
	}
	w.node.note(w.zone, losers)
}

// Create writes a new zone. Its serials count from base, or from an earlier and higher base of
// the name.
func (w Writer) Create(base uint32, settings any, sets map[Name]RRSet) {
	s := w.node.space(w.zone)
	s.Base = max(s.Base, base)
	values := setValues(sets)
	values[lifeKey] = encode(Life{Exists: true, Born: w.node.nextDot(s)})
	values[settingsKey] = encode(settings)
	w.write(values)
}

// Delete writes that the zone is gone.
func (w Writer) Delete() {
	s := w.node.space(w.zone)
	life, ok := decode[Life](s.Registers[lifeKey])
	if !ok {
		return
	}
	life.Exists = false
	w.write(map[string]json.RawMessage{lifeKey: encode(life)})
}

// SetSets writes records in one write. A set without records removes them.
func (w Writer) SetSets(sets map[Name]RRSet) {
	if len(sets) > 0 {
		w.write(setValues(sets))
	}
}

// SetSettings writes the SOA values.
func (w Writer) SetSettings(settings any) {
	w.write(map[string]json.RawMessage{settingsKey: encode(settings)})
}

// Lock keeps the records of name as set, which is nil for none.
func (w Writer) Lock(name Name, comment string, set *RRSet) {
	s := w.node.space(w.zone)
	lock := Lock{Locked: true, Comment: comment, Set: set, Since: w.node.nextDot(s)}
	w.write(map[string]json.RawMessage{lockKey(name): encode(lock)})
}

// Unlock allows changes of the records of name again.
func (w Writer) Unlock(name Name) {
	lock, ok := decode[Lock](w.node.space(w.zone).Registers[lockKey(name)])
	if !ok {
		return
	}
	lock.Locked = false
	w.write(map[string]json.RawMessage{lockKey(name): encode(lock)})
}

// Override lists the value of key in Global as a conflict, before a write of a server that
// has not applied it replaces it.
func (n *Node) Override(key string) {
	if r, ok := n.State.Global.Registers[key]; ok {
		n.note("", []Loser{{Key: key, Register: r}})
	}
}

// Replaced lists a zone that a server had before it joined, which the cluster's one replaced.
func (n *Node) Replaced(zone string, value any) {
	seq := n.State.Global.VV[n.clock.node] + 1
	r := Register{Value: encode(value), Stamp: n.clock.Next(), Seq: seq}
	n.note(zone, []Loser{{Key: replacedKey, Register: r}})
}

// Revert writes back what served before writes that do not work, and lists those as
// conflicts.
func (n *Node) Revert(zone string, sets map[Name]RRSet) {
	s := n.space(zone)
	var dropped []Loser
	for name := range sets {
		if r, ok := s.Registers[rrKey(name)]; ok {
			dropped = append(dropped, Loser{Key: rrKey(name), Register: r})
		}
	}
	n.note(zone, dropped)
	n.SetSets(zone, sets)
}

// RevertSettings is Revert for the SOA values.
func (n *Node) RevertSettings(zone string, settings any) {
	if r, ok := n.space(zone).Registers[settingsKey]; ok {
		n.note(zone, []Loser{{Key: settingsKey, Register: r}})
	}
	n.SetSettings(zone, settings)
}
