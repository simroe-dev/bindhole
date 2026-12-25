package share

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/statedir"
)

// conflictOf returns the one conflict of n of a kind.
func conflictOf(t *testing.T, n *node, kind string) Conflict {
	t.Helper()
	list := n.share.Status().Conflicts
	var found []Conflict
	for _, c := range list {
		if c.Kind == kind {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s has %d %s conflicts: %+v", n.name, len(found), kind, list)
	}
	return found[0]
}

// useIt has n serve the lost value, apply it, and all servers get it.
func (net *network) useIt(t *testing.T, n *node, c Conflict) {
	t.Helper()
	need, err := n.share.UseConflict(t.Context(), c.ID, n.zones)
	if err != nil {
		t.Fatal(err)
	}
	if need != statedir.NeedsNothing {
		apply(t, n.share, need)
	}
	net.sync(t)
}

func (net *network) requireNoConflicts(t *testing.T) {
	t.Helper()
	for _, n := range net.nodes() {
		if list := n.share.Status().Conflicts; len(list) > 0 {
			t.Errorf("%s still lists %+v", n.name, list)
		}
	}
}

// disagree has a and c change the same thing while c is cut off; c is later.
func (net *network) disagree(t *testing.T, a, c *node, change func(n *node)) {
	t.Helper()
	net.cut[c.url] = true
	change(a)
	change(c)
	net.sync(t)
	net.cut[c.url] = false
	net.sync(t)
}

func TestLostRecordsCanBeUsedInstead(t *testing.T) {
	net, a, b, c := three(t)
	net.cut[c.url] = true
	a.setA(t, "192.0.2.11")
	c.setA(t, "192.0.2.33")
	net.cut[c.url] = false
	net.sync(t)
	got := conflictOf(t, b, "records")
	if got.Name != "www" || got.Type != "A" || got.Server != "a" || !got.Usable ||
		!strings.Contains(string(got.Lost), "192.0.2.11") ||
		!strings.Contains(string(got.Served), "192.0.2.33") {
		t.Fatalf("conflict %+v", got)
	}
	net.useIt(t, b, got)
	net.requireSame(t, example, "www A 192.0.2.11")
	net.requireNoConflicts(t)
}

func TestDismissedConflictsAreGoneEverywhere(t *testing.T) {
	net, a, b, c := three(t)
	net.cut[c.url] = true
	a.setA(t, "192.0.2.11")
	c.setA(t, "192.0.2.33")
	net.cut[c.url] = false
	net.sync(t)
	got := conflictOf(t, b, "records")
	if err := b.share.DismissConflict(got.ID); err != nil {
		t.Fatal(err)
	}
	net.sync(t)
	net.requireNoConflicts(t)
	if err := a.share.DismissConflict(got.ID); err == nil {
		t.Error("dismissed twice")
	}
}

func TestLockedRecordsAreNotReplaced(t *testing.T) {
	net, a, b, c := three(t)
	net.cut[c.url] = true
	a.setA(t, "192.0.2.11")
	c.setA(t, "192.0.2.33")
	net.cut[c.url] = false
	net.sync(t)
	lock := bind.RecordLock{Name: "www", Type: "A"}
	if _, err := b.zones.LockRecords(t.Context(), example, lock); err != nil {
		t.Fatal(err)
	}
	got := conflictOf(t, b, "records")
	_, err := b.share.UseConflict(t.Context(), got.ID, b.zones)
	if err == nil || !strings.Contains(err.Error(), "lock") {
		t.Errorf("err is %v", err)
	}
	conflictOf(t, b, "records") // still listed
}

// The zone that a server had before it joined can be brought back.
func TestReplacedZoneCanBeUsedInstead(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	b.change(t, example, setWWW("192.0.2.9"))
	b.join(t, a)
	net.sync(t)
	got := conflictOf(t, b, "replaced")
	if !got.Usable || got.Zone != example ||
		string(got.Lost) != `{"www A":{"data":[["192.0.2.9"]],"ttl":null}}` ||
		!strings.Contains(string(got.Served), "192.0.2.1") {
		t.Fatalf("conflict %+v, lost %s, served %s", got, got.Lost, got.Served)
	}
	net.useIt(t, b, got)
	net.requireSame(t, example, "www A 192.0.2.9")
}

func TestLostOptionCanBeUsedInstead(t *testing.T) {
	net, a, b, c := three(t)
	net.disagree(t, a, c, func(n *node) {
		list := `["192.0.2.1"]`
		if n == c {
			list = `["198.51.100.0/24"]`
		}
		values := map[string]json.RawMessage{"allow-query": json.RawMessage(list)}
		if _, err := n.conf.SetOptions(t.Context(), values); err != nil {
			t.Fatal(err)
		}
		apply(t, n.share, statedir.NeedsReconfig)
	})
	got := conflictOf(t, b, "option")
	if got.Option != "allow-query" || !strings.Contains(string(got.Lost), "192.0.2.1") {
		t.Fatalf("conflict %+v", got)
	}
	net.useIt(t, b, got)
	for _, n := range net.nodes() {
		options, err := n.conf.Options(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if value := fmt.Sprint(options.Values["allow-query"]); value != "[192.0.2.1]" {
			t.Errorf("%s has allow-query %s", n.name, value)
		}
	}
}

func TestLostPasswordCanBeUsedInstead(t *testing.T) {
	net, a, b, c := three(t)
	mine := auth.NewHash("the password of a")
	net.disagree(t, a, c, func(n *node) {
		hash := mine
		if n == c {
			hash = auth.NewHash("the password of c")
		}
		n.logins.hashes[auth.Admin] = hash
		if err := n.share.Password(auth.Admin); err != nil {
			t.Fatal(err)
		}
	})
	got := conflictOf(t, b, "password")
	if got.Option != "admin" || string(got.Lost) != `"*"` || string(got.Served) != `"*"` {
		t.Fatalf("conflict %+v", got)
	}
	net.useIt(t, b, got)
	for _, n := range []*node{a, b, c} {
		if n.logins.Password(auth.Admin).String() != mine.String() {
			t.Errorf("%s has another password", n.name)
		}
	}
}

func TestWaitingZonesAreListed(t *testing.T) {
	net, a, b, _ := three(t)
	b.change(t, example, setWWW("192.0.2.66"))
	a.setA(t, "192.0.2.10")
	net.sync(t)
	if got := b.share.Waiting(); !slices.Equal(got, []string{example}) {
		t.Errorf("b waits for %q", got)
	}
	select {
	case <-b.share.kick: // drop what an earlier exchange has left
	default:
	}
	if err := b.share.Applied(t.Context(), statedir.NeedsReload, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.share.kick: // Run applies what waited
	default:
		t.Error("publishing does not wake Run")
	}
	if err := b.share.apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := b.share.Waiting(); len(got) > 0 {
		t.Errorf("b still waits for %q", got)
	}
}
