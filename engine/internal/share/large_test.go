//go:build !race

// The race detector takes minutes for the megabytes of this test, and the other tests cover
// the same code.

package share

import (
	"fmt"
	"strings"
	"testing"

	"bindhole/engine/internal/statedir"
)

// A zone that does not fit into one message goes over in pieces.
func TestLargeZonesGoInPieces(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	b.join(t, a)
	net.sync(t)
	text := strings.Repeat(" "+strings.Repeat("x", 250), 240) // 60 KB of one TXT record
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = fmt.Sprintf("t%d TXT%s", i, text)
	}
	a.createZone(t, "big.test", lines...)
	apply(t, a.share, statedir.NeedsReconfig)
	if size := zoneSize(a.share.node.State.Zones["big.test"]); size <= maxWhole {
		t.Fatalf("the zone has only %d bytes", size)
	}

	a.exchangeAll(t)
	if err := b.share.apply(t.Context()); err != nil {
		t.Fatal(err)
	}

	got, err := b.zones.Summary("big.test")
	if err != nil || got.Records != len(lines)+1 {
		t.Errorf("b has %d records, %v", got.Records, err)
	}
}
