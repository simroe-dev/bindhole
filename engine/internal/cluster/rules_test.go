package cluster

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

const zone = "example.test"

var www = Name{Owner: "www", Type: "A"}

// pair returns two servers that share a zone with www A 192.0.2.1. Their one clock makes each
// write later than all before it.
func pair(t *testing.T) (a, b *Node) {
	t.Helper()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	now := func() time.Time {
		at = at.Add(time.Second)
		return at
	}
	a, b = NewNode("a", now), NewNode("b", now)
	a.CreateZone(zone, 100, "soa", map[Name]RRSet{
		{Owner: "@", Type: "NS"}: set("ns."),
		www:                      set("192.0.2.1"),
	})
	pull(t, b, a)
	return a, b
}

func set(values ...string) RRSet {
	var s RRSet
	for _, v := range values {
		s.Data = append(s.Data, []string{v})
	}
	return s
}

// exchange syncs both ways until both have everything.
func exchange(t *testing.T, a, b *Node) {
	t.Helper()
	for range 3 {
		pull(t, a, b)
		pull(t, b, a)
	}
}

// records lists the records that n serves, like "www A 192.0.2.1".
func records(n *Node) string {
	z := zoneOf(n, zone)
	var lines []string
	for name, s := range z.Sets {
		for _, data := range s.Data {
			lines = append(lines, name.Owner+" "+name.Type+" "+strings.Join(data, " "))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "; ")
}

// lost lists the values that the conflicts of n hold, like "rr www A".
func lost(n *Node) []string {
	var list []string
	for _, c := range n.Conflicts() {
		list = append(list, c.Key+" "+string(c.Value))
	}
	return list
}

// check syncs both servers and requires the same records and conflicts on them.
func check(t *testing.T, a, b *Node, served string, conflicts ...string) {
	t.Helper()
	exchange(t, a, b)
	for _, n := range []*Node{a, b} {
		if got := records(n); got != served {
			t.Errorf("serves %q, want %q", got, served)
		}
		if got := lost(n); !slices.Equal(got, conflicts) {
			t.Errorf("conflicts %q, want %q", got, conflicts)
		}
	}
	if x, y := zoneOf(a, zone).Serial, zoneOf(b, zone).Serial; x != y {
		t.Errorf("serials %d and %d", x, y)
	}
}

func TestChangesOfOtherNamesBothStay(t *testing.T) {
	a, b := pair(t)
	a.SetSets(zone, map[Name]RRSet{{"mail", "A"}: set("192.0.2.2")})
	b.SetSets(zone, map[Name]RRSet{{"ftp", "A"}: set("192.0.2.3")})
	check(t, a, b, "@ NS ns.; ftp A 192.0.2.3; mail A 192.0.2.2; www A 192.0.2.1")
}

func TestLaterChangeWins(t *testing.T) {
	a, b := pair(t)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	b.SetSets(zone, map[Name]RRSet{www: set("192.0.2.3")})
	check(t, a, b, "@ NS ns.; www A 192.0.2.3", `rr www A {"data":[["192.0.2.2"]],"ttl":null}`)
}

func TestSameChangeIsNoConflict(t *testing.T) {
	a, b := pair(t)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	b.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	check(t, a, b, "@ NS ns.; www A 192.0.2.2")
}

func TestChangeSeenBeforeIsNoConflict(t *testing.T) {
	a, b := pair(t)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	pull(t, b, a)
	b.SetSets(zone, map[Name]RRSet{www: set("192.0.2.3")})
	check(t, a, b, "@ NS ns.; www A 192.0.2.3")
}

func TestLaterCNAMEWins(t *testing.T) {
	a, b := pair(t)
	a.SetSets(zone, map[Name]RRSet{{"shop", "A"}: set("192.0.2.2")})
	b.SetSets(zone, map[Name]RRSet{{"shop", "CNAME"}: set("www.example.test.")})
	check(t, a, b, "@ NS ns.; shop CNAME www.example.test.; www A 192.0.2.1",
		`rr shop A {"data":[["192.0.2.2"]],"ttl":null}`)
}

func TestDeletionBeatsUnseenChange(t *testing.T) {
	a, b := pair(t)
	a.DeleteZone(zone)
	b.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	check(t, a, b, "", `rr www A {"data":[["192.0.2.2"]],"ttl":null}`)
	if zoneOf(a, zone).Exists {
		t.Error("the zone still exists")
	}
}

func TestLockBeatsUnawareChange(t *testing.T) {
	a, b := pair(t)
	a.Lock(zone, www, "")
	b.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	conflict := `rr www A {"data":[["192.0.2.2"]],"ttl":null}`
	check(t, a, b, "@ NS ns.; www A 192.0.2.1", conflict)
	b.Unlock(zone, www)
	check(t, a, b, "@ NS ns.; www A 192.0.2.1", conflict) // it stays out
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.4")})
	check(t, a, b, "@ NS ns.; www A 192.0.2.4", conflict)
}

// A hand edit on a server that has the lock is its owner's choice, as on a single server.
func TestChangeThatSawTheLockWins(t *testing.T) {
	a, b := pair(t)
	a.Lock(zone, www, "")
	pull(t, b, a)
	b.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	check(t, a, b, "@ NS ns.; www A 192.0.2.2")
}

func TestLockKeepsZoneOfUnawareDeletion(t *testing.T) {
	a, b := pair(t)
	b.DeleteZone(zone)
	a.Lock(zone, www, "")
	check(t, a, b, "@ NS ns.; www A 192.0.2.1")
}

func TestNewZoneHasNoOldRecords(t *testing.T) {
	a, b := pair(t)
	a.DeleteZone(zone)
	pull(t, b, a)
	before := zoneOf(a, zone).Serial
	b.CreateZone(zone, 1, "soa", map[Name]RRSet{{"@", "NS"}: set("ns2.")})
	check(t, a, b, "@ NS ns2.")
	if after := zoneOf(a, zone).Serial; after <= max(before, 100) {
		t.Errorf("the serial is %d", after)
	}
}

// A raised serial is no write, but the other servers have to take it.
func TestRaisedSerialSpreads(t *testing.T) {
	a, b := pair(t)
	a.RaiseSerial(zone, 5000)
	check(t, a, b, "@ NS ns.; www A 192.0.2.1")
	if got := zoneOf(b, zone).Serial; got != 5000 {
		t.Errorf("the serial is %d, want 5000", got)
	}
	b.RaiseSerial(zone, 3000) // an older one changes nothing
	if got := zoneOf(b, zone).Serial; got != 5000 {
		t.Errorf("the serial is %d, want 5000", got)
	}
}

func TestLoadedServerWritesAfterItsState(t *testing.T) {
	a, _ := pair(t)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.9")})
	data := encode(a.State)
	state, ok := decode[State](Register{Value: data})
	if !ok {
		t.Fatal("the state does not load")
	}
	// Its wall clock is behind: still, the next write is later than all.
	loaded := LoadNode("a", state, func() time.Time { return time.Unix(0, 0) })
	loaded.SetSets(zone, map[Name]RRSet{www: set("192.0.2.10")})
	if got := records(loaded); got != "@ NS ns.; www A 192.0.2.10" {
		t.Errorf("serves %q", got)
	}
}

func TestDismissedConflictIsGoneEverywhere(t *testing.T) {
	a, b := pair(t)
	a.SetGlobal("password admin", "first")
	b.SetGlobal("password admin", "second")
	exchange(t, a, b)
	list := a.Conflicts()
	if len(list) != 1 || list[0].Zone != "" || string(list[0].Value) != `"first"` {
		t.Fatalf("conflicts %+v", list)
	}
	a.Dismiss(list[0].ID)
	exchange(t, a, b)
	if len(a.Conflicts()) > 0 || len(b.Conflicts()) > 0 {
		t.Errorf("still listed: %q %q", lost(a), lost(b))
	}
	for _, n := range []*Node{a, b} {
		if _, ok := n.State.Global.Registers[list[0].ID]; ok {
			t.Error("a server keeps the value of the dismissed conflict")
		}
	}
	if !maps.EqualFunc(a.State.Global.Registers, b.State.Global.Registers,
		func(x, y Register) bool { return string(x.Value) == string(y.Value) }) {
		t.Error("the servers share different values")
	}
}

// B has merged A's change, but its files do not show it yet.
func TestUnseenByTheWriterIsAConflict(t *testing.T) {
	a, b := pair(t)
	seen := b.State.Zones[zone].VV.Join(nil)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.10")})
	pull(t, b, a)
	b.At(zone, seen).SetSets(map[Name]RRSet{www: set("192.0.2.20")})
	check(t, a, b, "@ NS ns.; www A 192.0.2.20", `rr www A {"data":[["192.0.2.10"]],"ttl":null}`)
}

func TestUnseenByADeletionIsListed(t *testing.T) {
	a, b := pair(t)
	seen := b.State.Zones[zone].VV.Join(nil)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.10")})
	pull(t, b, a)
	b.At(zone, seen).Delete()
	check(t, a, b, "", `rr www A {"data":[["192.0.2.10"]],"ttl":null}`)
}

func TestForgetDeletedRecords(t *testing.T) {
	a, b := pair(t)
	if a.Forget(zone) {
		t.Error("forgot records of a zone that exists")
	}
	a.DeleteZone(zone)
	exchange(t, a, b)

	if !a.Forget(zone) || a.Forget(zone) {
		t.Error("want the records forgotten once")
	}

	for key := range a.State.Zones[zone].Registers {
		if strings.HasPrefix(key, "rr ") {
			t.Errorf("still has %q", key)
		}
	}
	// A server that has not forgotten them yet does not bring them back.
	exchange(t, a, b)
	check(t, a, b, "")
}

// A server whose files still show a deleted zone can lock a name in it, which keeps the zone.
// Another that has forgotten its records gets them back.
func TestLockBringsBackForgottenRecords(t *testing.T) {
	a, b := pair(t)
	seen := b.State.Zones[zone].VV.Join(nil)
	a.DeleteZone(zone)
	pull(t, b, a)
	a.Forget(zone)

	locked := set("192.0.2.1")
	b.At(zone, seen).Lock(www, "", &locked)
	exchange(t, a, b)

	check(t, a, b, "@ NS ns.; www A 192.0.2.1")
}

func TestRevertListsWhatItDrops(t *testing.T) {
	a, b := pair(t)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.10")})
	a.Revert(zone, map[Name]RRSet{www: set("192.0.2.1")})
	check(t, a, b, "@ NS ns.; www A 192.0.2.1", `rr www A {"data":[["192.0.2.10"]],"ttl":null}`)
}

func TestRemovedServerStaysOut(t *testing.T) {
	a, b := pair(t)
	a.SetMember("b", Member{Name: "b"})
	a.SetMember("c", Member{Name: "c"})
	exchange(t, a, b)
	a.RemoveMember("c")
	b.SetMember("c", Member{Name: "c again"}) // a later write does not bring it back
	check(t, a, b, "@ NS ns.; www A 192.0.2.1")
	if _, ok := b.State.Members()["c"]; ok || !b.State.Removed("c") {
		t.Errorf("c is still a member: %v", b.State.Members())
	}
	if _, ok := b.State.Members()["b"]; !ok {
		t.Error("b is not a member")
	}
}

// Written is what an undo goes by: the later of the records and a lock of them.
func TestWrittenIsTheLatestWrite(t *testing.T) {
	a, _ := pair(t)
	space := a.State.Zones[zone]
	created := space.Written(www)
	a.Lock(zone, www, "")

	if locked := space.Written(www); locked.Compare(created) <= 0 {
		t.Errorf("after the lock, www was written at %+v, not after %+v", locked, created)
	}
	a.Unlock(zone, www)
	a.SetSets(zone, map[Name]RRSet{www: set("192.0.2.2")})
	if changed := space.Written(www); changed != space.Registers[rrKey(www)].Stamp {
		t.Errorf("after the change, www was written at %+v", changed)
	}
}

func TestKeysSayWhatTheyHold(t *testing.T) {
	for key, want := range map[string]struct {
		kind string
		name Name
	}{
		rrKey(www):   {KindRecords, www},
		lockKey(www): {KindLock, www},
		settingsKey:  {KindSettings, Name{}},
		lifeKey:      {KindZone, Name{}},
	} {
		if kind, name := Kind(key); kind != want.kind || name != want.name {
			t.Errorf("%q holds %s of %v", key, kind, name)
		}
	}
	var name Name
	if err := name.UnmarshalText([]byte("www")); err == nil {
		t.Errorf("read %v from a name without a type", name)
	}
}

// A server that has not applied a value lists it before it writes its own over it.
func TestOverriddenValueIsListed(t *testing.T) {
	a, _ := pair(t)
	a.Override("option version")
	a.SetGlobal("option version", "none")
	a.Override("option version")
	a.SetGlobal("option version", "other")

	if got := lost(a); len(got) != 1 || got[0] != `option version "none"` {
		t.Errorf("lists %q", got)
	}
}
