package share

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/statedir"
)

// act is what happens on one server of a test.
type act func(t *testing.T, n *node)

func nothing(*testing.T, *node) {}

func adds(zone string) act {
	return func(t *testing.T, n *node) { n.createZone(t, zone, "www A 192.0.2.7") }
}

func removes(zone string) act {
	return func(t *testing.T, n *node) {
		if _, err := n.zones.Delete(t.Context(), zone); err != nil {
			t.Fatal(err)
		}
	}
}

func readdress(address string) act {
	return func(t *testing.T, n *node) { n.change(t, example, setWWW(address)) }
}

func applied(done statedir.Need, change act) act {
	return func(t *testing.T, n *node) {
		change(t, n)
		apply(t, n.share, done)
	}
}

// reserve locks a name in a zone that no server has.
func reserve(zone string) act {
	return func(_ *testing.T, n *node) {
		n.share.mu.Lock()
		defer n.share.mu.Unlock()
		n.share.node.Zone(zone).Lock(cluster.Name{Owner: "www", Type: "A"}, "", nil)
	}
}

// applyZone brings a zone up to what the state says of it, by the zone's file here and what
// this server published last. a changes it and applies, which reaches b; b has changes of its
// own that wait for an apply.
func TestApplyZone(t *testing.T) {
	const fresh, ghost = "new.test", "ghost.test"
	deleted := applied(statedir.NeedsReconfig, removes(example))
	added := applied(statedir.NeedsReconfig, adds(fresh))
	changed := applied(statedir.NeedsReload, readdress("192.0.2.10"))
	for name, tc := range map[string]struct {
		zone    string
		a, b    act
		blocked bool // named.conf has changes that wait on b
		want    error
		records string // of b's file, "" for no file
	}{
		"never created": {zone: ghost, a: reserve(ghost), b: nothing},
		"up to date":    {zone: example, a: nothing, b: nothing, records: "www A 192.0.2.1"},
		"changed":       {zone: example, a: changed, b: nothing, records: "www A 192.0.2.10"},
		"changed, while named.conf waits": {zone: example, a: changed, b: nothing,
			blocked: true, records: "www A 192.0.2.10"},
		"changed, and edited here": {zone: example, a: changed, b: readdress("192.0.2.20"),
			want: bind.ErrEdited, records: "www A 192.0.2.20"},
		"new": {zone: fresh, a: added, b: nothing, records: "www A 192.0.2.7"},
		"new, while named.conf waits": {zone: fresh, a: added, b: nothing, blocked: true,
			want: bind.ErrEdited},
		"new, and added here": {zone: fresh, a: added, b: adds(fresh), want: bind.ErrEdited,
			records: "www A 192.0.2.7"},
		"deleted": {zone: example, a: deleted, b: nothing},
		"deleted, while named.conf waits": {zone: example, a: deleted, b: nothing,
			blocked: true, want: bind.ErrEdited, records: "www A 192.0.2.1"},
		"deleted on both": {zone: example, a: deleted, b: removes(example)},
		"changed, and deleted here": {zone: example, a: changed, b: removes(example),
			want: bind.ErrEdited},
	} {
		t.Run(name, func(t *testing.T) {
			net := newNetwork()
			a, b := net.add(t, "a"), net.add(t, "b")
			b.join(t, a)
			net.sync(t)
			tc.b(t, b)
			tc.a(t, a)
			a.exchangeAll(t) // b has a's state, but has not applied it

			err := b.applyZone(t, tc.zone, tc.blocked)

			if !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
			b.requireFile(t, tc.zone, tc.records)
		})
	}
}

// applyZone does what apply does with one zone.
func (n *node) applyZone(t *testing.T, zone string, blocked bool) error {
	t.Helper()
	n.share.mu.Lock()
	defer n.share.mu.Unlock()
	files, err := n.zones.List()
	if err != nil {
		t.Fatal(err)
	}
	return n.share.applyZone(t.Context(), zone, files, &changes{blocked: blocked})
}

// requireFile fails unless the file of the zone has the records, or none for "".
func (n *node) requireFile(t *testing.T, zone, records string) {
	t.Helper()
	_, err := os.Stat(n.zones.File(zone))
	if records == "" {
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s has a file of %s: %v", n.name, zone, err)
		}
		return
	}
	if got, _ := n.zone(t, zone); got != records {
		t.Errorf("%s has %q in %s, want %q", n.name, got, zone, records)
	}
}

// What named-checkzone of one server refuses of the SOA values is undone on all servers.
func TestRefusedSettingsAreUndone(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	b.join(t, a)
	net.sync(t)
	strict := filepath.Join(t.TempDir(), "checkzone")
	write(t, strict, "#!/bin/sh\nif grep -q 7777 \"$6\"; then\n"+
		"  echo \"zone $5/IN: this refresh is too long\"\n  exit 1\nfi\necho OK\n")
	if err := os.Chmod(strict, 0o755); err != nil {
		t.Fatal(err)
	}
	b.zones.Checkzone.Path = strict // as if b ran another BIND

	applied(statedir.NeedsReload, func(t *testing.T, n *node) {
		n.change(t, example, func(z *bind.Zone) error {
			soa := z.SOA()
			soa.Refresh = 7777
			return z.SetSOA(soa, z.DefaultTTL())
		})
	})(t, a)
	net.sync(t)

	for _, n := range []*node{a, b} {
		z, err := n.zones.Get(example)
		if err != nil || z.SOA().Refresh != 14400 {
			t.Errorf("%s has %+v, %v", n.name, z.SOA(), err)
		}
	}
	list := a.share.Status().Conflicts
	if len(list) == 0 || !strings.Contains(string(list[0].Lost), "7777") {
		t.Errorf("a lists %+v", list)
	}
}
