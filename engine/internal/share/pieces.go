package share

import (
	"maps"
	"slices"

	"bindhole/engine/internal/cluster"
)

const (
	// maxWhole is about the largest zone that goes into one message, which has at most
	// 16 MiB once it is sealed. A larger one comes in pieces of about pieceSize.
	maxWhole  = 10 << 20
	pieceSize = 8 << 20
	// registerSize is about what a register takes in a message, besides its key and value.
	registerSize = 150
)

// piece is some of the registers of a zone that is too large for one message, in the order of
// their keys.
type piece struct {
	Zone      string                      `json:"zone"`
	VV        cluster.VV                  `json:"vv"` // of the zone, the same in all its pieces
	Base      uint32                      `json:"base,omitempty"`
	After     string                      `json:"after"` // the last key before this piece, "" at first
	Registers map[string]cluster.Register `json:"registers"`
	Last      bool                        `json:"last,omitempty"`
}

// progress is how far a server has come with a zone that it gets in pieces.
type progress struct {
	VV    cluster.VV `json:"vv"`
	After string     `json:"after"` // the last key that has arrived
}

// arriving is a zone that comes in pieces. It is merged once it is whole, as a part of it
// would be served as the zone.
type arriving struct {
	space *cluster.Space
	after string
}

// sizeOf is about what a register takes in a message.
func sizeOf(key string, r cluster.Register) int {
	return registerSize + len(key) + len(r.Value) + 60*len(r.Seen)
}

func zoneSize(s *cluster.Space) int {
	size := 0
	for key, r := range s.Registers {
		size += sizeOf(key, r)
	}
	return size
}

// batch keeps what of state fits into one message: whole zones, or the next piece of one that
// is too large, after what the receiver has of it. It reports whether it has left some out.
func batch(state cluster.State, has map[string]progress) (cluster.State, *piece, bool) {
	fitting := cluster.State{Global: state.Global, Zones: map[string]*cluster.Space{}}
	size := 0
	for _, zone := range slices.Sorted(maps.Keys(state.Zones)) {
		space := state.Zones[zone]
		n := zoneSize(space)
		if n > maxWhole && len(fitting.Zones) == 0 {
			next := cut(zone, space, has[zone])
			return fitting, next, !next.Last || len(state.Zones) > 1
		}
		size += n
		if size > maxBatch && len(fitting.Zones) > 0 {
			return fitting, nil, true
		}
		fitting.Zones[zone] = space
	}
	return fitting, nil, false
}

// cut returns the piece of a zone after what the receiver has, or the first one if the zone
// has changed since.
func cut(zone string, s *cluster.Space, has progress) *piece {
	p := &piece{Zone: zone, VV: s.VV, Base: s.Base, Registers: map[string]cluster.Register{}}
	if maps.Equal(has.VV, s.VV) {
		p.After = has.After
	}
	size := 0
	for _, key := range slices.Sorted(maps.Keys(s.Registers)) {
		if key <= p.After {
			continue
		}
		size += sizeOf(key, s.Registers[key])
		if size > pieceSize && len(p.Registers) > 0 {
			return p
		}
		p.Registers[key] = s.Registers[key]
	}
	p.Last = true
	return p
}

// add takes a piece that the peer sends, and returns the zone once it is whole.
func (p *peer) add(next *piece) (*cluster.Space, bool) {
	got := p.arriving[next.Zone]
	switch {
	case next.After == "":
		got = &arriving{space: cluster.NewSpace()}
		got.space.VV = next.VV
		p.arriving[next.Zone] = got
	case got == nil || got.after != next.After || !maps.Equal(got.space.VV, next.VV):
		delete(p.arriving, next.Zone) // the sender starts over
		return nil, false
	}
	maps.Copy(got.space.Registers, next.Registers)
	got.space.Base = max(got.space.Base, next.Base)
	if len(next.Registers) > 0 {
		got.after = slices.Max(slices.Collect(maps.Keys(next.Registers)))
	}
	if !next.Last {
		return nil, false
	}
	delete(p.arriving, next.Zone)
	return got.space, true
}

// progress is how far this server has come with the zones that the peer sends in pieces.
func (p *peer) progress() map[string]progress {
	list := map[string]progress{}
	for zone, got := range p.arriving {
		list[zone] = progress{got.space.VV, got.after}
	}
	return list
}
