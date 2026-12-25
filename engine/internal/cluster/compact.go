package cluster

import (
	"maps"
	"strings"
)

// What nobody can see any more goes, on each server by itself. Whoever lacks a write of a
// zone gets all of the zone that the sender has, so a server can drop records that it may
// need again: they come back with the write that needs them.

// Forget drops the records of a deleted zone that the deletion had seen, and reports whether
// there were any. Only a server whose files no longer have the zone may call it: one whose
// files still show it can lock a name in it, which keeps the zone and needs all of them.
func (n *Node) Forget(zone string) bool {
	s, ok := n.State.Zones[zone]
	if !ok {
		return false
	}
	life, ok := decode[Life](s.Registers[lifeKey])
	if !ok || s.alive(life) {
		return false
	}
	deletion, before := s.Registers[lifeKey], len(s.Registers)
	maps.DeleteFunc(s.Registers, func(key string, r Register) bool {
		return strings.HasPrefix(key, "rr ") && deletion.Knows(r.Dot())
	})
	return len(s.Registers) < before
}

// compactConflicts drops the values that dismissed conflicts lost. The dismissals stay, so
// that none of them comes back.
func (n *Node) compactConflicts() {
	maps.DeleteFunc(n.State.Global.Registers, func(key string, _ Register) bool {
		_, dismissed := n.State.Global.Registers[dismissedPrefix+key]
		return IsConflict(key) && dismissed
	})
}
