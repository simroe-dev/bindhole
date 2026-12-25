package share

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"bindhole/engine/internal/cluster"
)

// largeSpace has a zone whose registers need several messages.
func largeSpace() *cluster.Space {
	space := cluster.NewSpace()
	space.VV = cluster.VV{"a": 1}
	space.Base = 7
	value := json.RawMessage(`"` + strings.Repeat("x", 3<<20) + `"`)
	for i := range 6 {
		space.Registers[fmt.Sprintf("rr host%d TXT", i)] = cluster.Register{Value: value, Seq: 1}
	}
	return space
}

// A zone that does not fit into one message arrives whole from its pieces.
func TestPieces(t *testing.T) {
	space := largeSpace()
	state := cluster.State{Zones: map[string]*cluster.Space{"big.test": space}}
	receiver := &peer{arriving: map[string]*arriving{}}
	pieces := 0
	for {
		fitting, next, more := batch(state, receiver.progress())
		if len(fitting.Zones) > 0 || next == nil {
			t.Fatalf("got %d whole zones and the piece %v", len(fitting.Zones), next)
		}
		if data, err := json.Marshal(next); err != nil || len(data) > 12<<20 {
			t.Fatalf("a piece of %d bytes, %v", len(data), err)
		}
		pieces++
		got, whole := receiver.add(next)
		if whole == more || pieces > 6 {
			t.Fatalf("piece %d: whole %v, more %v", pieces, whole, more)
		}
		if whole {
			if !maps.EqualFunc(got.Registers, space.Registers,
				func(a, b cluster.Register) bool { return string(a.Value) == string(b.Value) }) {
				t.Errorf("got %d registers, want %d", len(got.Registers), len(space.Registers))
			}
			if !got.VV.Covers(space.VV) || got.Base != space.Base {
				t.Errorf("got %v from %d", got.VV, got.Base)
			}
			break
		}
	}
	if pieces < 2 {
		t.Errorf("sent in %d piece", pieces)
	}
}

// A zone that changes while it goes over starts over.
func TestPiecesOfAChangedZone(t *testing.T) {
	space := largeSpace()
	receiver := &peer{arriving: map[string]*arriving{}}
	first := cut("big.test", space, progress{})
	receiver.add(first)
	has := receiver.progress()["big.test"]

	space.VV = cluster.VV{"a": 2}
	again := cut("big.test", space, has)

	if again.After != "" {
		t.Errorf("goes on after %q", again.After)
	}
	// A piece that does not follow what has come is dropped.
	stale := *first
	stale.After = "rr host9 TXT"
	if _, whole := receiver.add(&stale); whole || len(receiver.arriving) > 0 {
		t.Errorf("kept %v", receiver.progress())
	}
}

// Small zones go whole, the large one after them.
func TestSmallZonesGoFirst(t *testing.T) {
	small := cluster.NewSpace()
	state := cluster.State{Zones: map[string]*cluster.Space{"a.test": small, "big.test": largeSpace()}}

	fitting, next, more := batch(state, nil)

	if len(fitting.Zones) != 1 || fitting.Zones["a.test"] == nil || next != nil || !more {
		t.Errorf("got %v, %v, %v", fitting.Zones, next, more)
	}
}
