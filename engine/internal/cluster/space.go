package cluster

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
)

// Dot names a write: the Seq-th write of a server in a space.
type Dot struct {
	Node NodeID `json:"node"`
	Seq  uint64 `json:"seq"`
}

// VV counts the writes of each server that a space has seen.
type VV map[NodeID]uint64

// Has reports whether v has seen the write d.
func (v VV) Has(d Dot) bool { return v[d.Node] >= d.Seq }

// Covers reports whether v has seen all writes that w counts.
func (v VV) Covers(w VV) bool {
	for node, seq := range w {
		if v[node] < seq {
			return false
		}
	}
	return true
}

// Join returns a new VV with the larger count of each server.
func (v VV) Join(w VV) VV {
	out := VV{}
	maps.Copy(out, v)
	for node, seq := range w {
		out[node] = max(out[node], seq)
	}
	return out
}

// Sum returns the number of writes that v has seen.
func (v VV) Sum() uint64 {
	var total uint64
	for _, seq := range v {
		total += seq
	}
	return total
}

// Register is the latest write of one value.
type Register struct {
	Value json.RawMessage `json:"value"` // null: removed
	Stamp Stamp           `json:"stamp"`
	Seq   uint64          `json:"seq"`  // the number of the write of its server in the space
	Seen  VV              `json:"seen"` // what the server had seen before the write
}

// Dot returns the write that the register holds.
func (r Register) Dot() Dot { return Dot{Node: r.Stamp.Node, Seq: r.Seq} }

// Knows reports whether the register is the write d, or its writer had seen it.
func (r Register) Knows(d Dot) bool { return d == r.Dot() || r.Seen.Has(d) }

// Space is a zone, or what all servers share besides zones.
type Space struct {
	VV        VV                  `json:"vv"`
	Registers map[string]Register `json:"registers"`
	// Base is what the serial of a zone counts from. It only grows.
	Base uint32 `json:"base,omitempty"`
}

// NewSpace returns a space without writes.
func NewSpace() *Space {
	return &Space{VV: VV{}, Registers: map[string]Register{}}
}

// Clone returns a copy of the space. The values are shared, as no one changes them.
func (s *Space) Clone() *Space {
	out := NewSpace()
	out.Base = s.Base
	maps.Copy(out.VV, s.VV)
	maps.Copy(out.Registers, s.Registers)
	return out
}

// Write records values as one write of the server of clock, and returns it. Without values,
// nothing happens.
func (s *Space) Write(clock *Clock, values map[string]json.RawMessage) Dot {
	dot, _ := s.write(clock, s.VV, values)
	return dot
}

// write is Write by a server that has seen only seen of the space, besides its own writes. It
// returns the values that it replaced without having seen them.
func (s *Space) write(
	clock *Clock, seen VV, values map[string]json.RawMessage,
) (Dot, []Loser) {
	if len(values) == 0 {
		return Dot{}, nil
	}
	stamp := clock.Next()
	dot := Dot{Node: stamp.Node, Seq: s.VV[stamp.Node] + 1}
	if own := s.VV[stamp.Node]; own > 0 {
		seen = seen.Join(VV{stamp.Node: own})
	} else {
		seen = seen.Join(nil) // a copy, as the space goes on counting
	}
	var losers []Loser
	for _, key := range slices.Sorted(maps.Keys(values)) {
		r := Register{Value: values[key], Stamp: stamp, Seq: dot.Seq, Seen: seen}
		if old, ok := s.Registers[key]; ok && concurrent(r, old) {
			losers = append(losers, Loser{Key: key, Register: old})
		}
		s.Registers[key] = r
	}
	s.VV[dot.Node] = dot.Seq
	return dot, losers
}

// Loser is a write that is not served: one that a concurrent write has replaced, or one that a
// rule keeps out.
type Loser struct {
	Key      string
	Register Register
}

// Merge adds what o has to s, which keeps the later write of each value. It returns the values
// that lost to a write whose server had not seen them.
func (s *Space) Merge(o *Space) []Loser {
	var losers []Loser
	for _, key := range slices.Sorted(maps.Keys(o.Registers)) {
		mine, ok := s.Registers[key]
		if !ok {
			s.Registers[key] = o.Registers[key]
			continue
		}
		winner, loser := mine, o.Registers[key]
		if loser.Stamp.Compare(winner.Stamp) > 0 {
			winner, loser = loser, winner
		}
		if concurrent(winner, loser) {
			losers = append(losers, Loser{Key: key, Register: loser})
		}
		s.Registers[key] = winner
	}
	s.VV = s.VV.Join(o.VV)
	s.Base = max(s.Base, o.Base)
	return losers
}

// concurrent reports whether two writes clash: neither server had seen the other's, and they
// differ.
func concurrent(a, b Register) bool {
	unaware := !a.Knows(b.Dot()) && !b.Knows(a.Dot())
	return unaware && !bytes.Equal(a.Value, b.Value)
}
