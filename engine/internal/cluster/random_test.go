package cluster

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"
)

const simZone = "example.test"

// The steps of a simulation; half of them are syncs.
var simActions = []string{
	"sync", "sync", "sync", "sync", "sync", "sync", "sync", "sync",
	"sets", "settings", "lock", "unlock", "delete", "create", "global", "dismiss",
	"look", "stale sets", "stale delete", "stale lock", "forget",
}

// sim is a cluster of three servers whose clocks disagree.
type sim struct {
	t       *testing.T
	nodes   []*Node
	served  []servedZone // the last zone that each server had
	looked  []VV         // what the files of each server showed last
	forgets bool         // whether servers drop the records of deleted zones
	step    int          // which the clocks follow, so that two runs stamp alike
}

type servedZone struct {
	content string
	serial  uint32
}

func newSim(t *testing.T) *sim {
	s := &sim{t: t, served: make([]servedZone, 3), looked: make([]VV, 3)}
	for i, skew := range []time.Duration{0, 3 * time.Second, -2 * time.Second} {
		start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Add(skew)
		now := func() time.Time { return start.Add(time.Duration(s.step) * time.Millisecond) }
		s.nodes = append(s.nodes, NewNode(NodeID("abc"[i:i+1]), now))
	}
	return s
}

// simulate makes random changes on the servers, with syncs in between, and requires that they
// all end up with the same. It does so twice, and the servers that drop the records of
// deleted zones must serve just what the others do.
func simulate(t *testing.T, next func(n int) int) {
	// What each step draws is replayed step by step, as a step can draw more or less the
	// second time, such as with fewer conflicts to dismiss.
	var drawn [200][]int
	kept := run(t, false, func(step, n int) int {
		drawn[step] = append(drawn[step], next(n))
		return drawn[step][len(drawn[step])-1]
	})
	var used [200]int
	forgot := run(t, true, func(step, n int) int {
		used[step]++
		if used[step] > len(drawn[step]) {
			return 0
		}
		return drawn[step][used[step]-1] % n
	})
	for i := range kept.nodes {
		got, want := servedBy(forgot.nodes[i]), servedBy(kept.nodes[i])
		if !reflect.DeepEqual(got, want) {
			t.Errorf("node %d serves %+v after forgetting, and %+v without", i, got, want)
		}
	}
}

// run makes the changes that next chooses on three servers, and syncs them in the end.
func run(t *testing.T, forgets bool, next func(step, n int) int) *sim {
	s := newSim(t)
	s.forgets = forgets
	s.nodes[0].CreateZone(simZone, 1000, "settings", map[Name]RRSet{
		{Owner: "@", Type: "NS"}:  {Data: [][]string{{"ns."}}},
		{Owner: "www", Type: "A"}: {Data: [][]string{{"192.0.2.1"}}},
	})
	pull(t, s.nodes[1], s.nodes[0])
	pull(t, s.nodes[2], s.nodes[0])
	for step := range 200 {
		s.step = step
		pick := func(n int) int { return next(step, n) }
		i := pick(len(s.nodes))
		s.act(pick, i)
		s.checkSerial(i)
	}
	s.gossip()
	s.checkConverged()
	return s
}

// servedBy is what a server serves of the zone. What a deletion keeps out is not served.
func servedBy(n *Node) Zone {
	z := zoneOf(n, simZone)
	if !z.Exists {
		z.Shadowed = nil
	}
	return z
}

func (s *sim) act(next func(int) int, i int) {
	n := s.nodes[i]
	action := simActions[next(len(simActions))]
	switch action {
	case "sync":
		if j := next(len(s.nodes)); j != i {
			pull(s.t, n, s.nodes[j])
		}
	case "sets":
		n.SetSets(simZone, randomSets(next))
	case "settings":
		n.SetSettings(simZone, next(1000))
	case "lock": // as of an up-to-date server, which has no zone to lock once it is deleted
		if zoneOf(n, simZone).Exists {
			n.Lock(simZone, randomName(next), "held")
		}
	case "unlock":
		if zoneOf(n, simZone).Exists {
			n.Unlock(simZone, randomName(next))
		}
	case "delete":
		n.DeleteZone(simZone)
	case "create":
		n.CreateZone(simZone, uint32(next(2000)), "settings", randomSets(next))
	case "global":
		n.SetGlobal("password admin", next(1000))
	case "dismiss":
		if list := n.Conflicts(); len(list) > 0 {
			n.Dismiss(list[next(len(list))].ID)
		}
	default:
		s.actBehind(action, next, i)
	}
}

// actBehind writes as a server whose files lag behind what it has merged.
func (s *sim) actBehind(action string, next func(int) int, i int) {
	n := s.nodes[i]
	switch action {
	case "look":
		s.looked[i] = n.State.Zones[simZone].VV.Join(nil)
	case "stale delete":
		n.At(simZone, s.looked[i]).Delete()
	case "stale lock": // of files that still show the zone
		if !s.gone(i) {
			n.At(simZone, s.looked[i]).Lock(randomName(next), "held", nil)
		}
	case "forget":
		if s.forgets && s.gone(i) {
			n.Forget(simZone)
		}
	default:
		n.At(simZone, s.looked[i]).SetSets(randomSets(next))
	}
}

// gone reports whether the files of server i show that the zone is deleted.
func (s *sim) gone(i int) bool {
	space := s.nodes[i].State.Zones[simZone]
	life := space.Registers[lifeKey]
	return !zoneOf(s.nodes[i], simZone).Exists && s.looked[i].Has(life.Dot())
}

// checkSerial requires a higher serial whenever a server serves something else, or secondaries
// would not take it.
func (s *sim) checkSerial(i int) {
	z := zoneOf(s.nodes[i], simZone)
	if !z.Exists {
		return
	}
	now := servedZone{content: fmt.Sprintf("%v %s", z.Sets, z.Settings), serial: z.Serial}
	last := s.served[i]
	if now.content != last.content && now.serial <= last.serial {
		s.t.Errorf("node %d serves %s with serial %d, after %s with %d",
			i, now.content, now.serial, last.content, last.serial)
	}
	s.served[i] = now
}

// pull gives dst what src has and dst lacks, through JSON as between servers.
func pull(t *testing.T, dst, src *Node) {
	data, err := json.Marshal(src.State.Lacking(dst.State.Digest()))
	if err != nil {
		t.Fatal(err)
	}
	var remote State
	if err := json.Unmarshal(data, &remote); err != nil {
		t.Fatal(err)
	}
	dst.Merge(remote)
}

// gossip syncs all servers with all others until nothing moves any more.
func (s *sim) gossip() {
	for range 20 {
		before := s.states()
		for _, dst := range s.nodes {
			for _, src := range s.nodes {
				if dst != src {
					pull(s.t, dst, src)
				}
			}
		}
		if slices.Equal(before, s.states()) {
			return
		}
	}
	s.t.Fatal("the servers do not settle")
}

func (s *sim) states() []string {
	states := make([]string, len(s.nodes))
	for i, n := range s.nodes {
		data, err := json.Marshal(n.State)
		if err != nil {
			s.t.Fatal(err)
		}
		states[i] = string(data)
	}
	return states
}

func (s *sim) checkConverged() {
	states := s.states()
	for i, n := range s.nodes[1:] {
		if !s.forgets && states[i+1] != states[0] {
			s.t.Errorf("node %d has another state than node 0:\n%s\n%s", i+1, states[i+1], states[0])
		}
		if got, want := servedBy(n), servedBy(s.nodes[0]); !reflect.DeepEqual(got, want) {
			s.t.Errorf("node %d serves %+v, node 0 %+v", i+1, got, want)
		}
	}
	checkCNAMEs(s.t, zoneOf(s.nodes[0], simZone))
}

// checkCNAMEs requires what named does: a CNAME stands alone at its name.
func checkCNAMEs(t *testing.T, z Zone) {
	types := map[string][]string{}
	for name := range z.Sets {
		types[name.Owner] = append(types[name.Owner], name.Type)
	}
	for owner, list := range types {
		if len(list) > 1 && slices.Contains(list, "CNAME") {
			t.Errorf("%s has %v", owner, slices.Sorted(slices.Values(list)))
		}
	}
}

func zoneOf(n *Node, zone string) Zone {
	if s, ok := n.State.Zones[zone]; ok {
		return s.Zone()
	}
	return Zone{}
}

func randomName(next func(int) int) Name {
	owners := []string{"@", "www", "mail", "a.b"}
	types := []string{"A", "TXT", "CNAME"}
	return Name{Owner: owners[next(len(owners))], Type: types[next(len(types))]}
}

// randomSets has up to two sets of up to two records, or none to remove them.
func randomSets(next func(int) int) map[Name]RRSet {
	sets := map[Name]RRSet{}
	for range 1 + next(2) {
		var data [][]string
		for i := range next(3) {
			data = append(data, []string{fmt.Sprintf("v%d-%d", i, next(5))})
		}
		sets[randomName(next)] = RRSet{Data: data}
	}
	return maps.Clone(sets)
}

func TestRandomEditsConverge(t *testing.T) {
	for seed := range uint64(250) { // each runs twice
		rng := rand.New(rand.NewPCG(seed, 1))
		t.Run(fmt.Sprint(seed), func(t *testing.T) { simulate(t, rng.IntN) })
	}
}

func FuzzConverge(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15})
	f.Add([]byte{1, 12, 0, 13, 2, 8, 1, 0, 2, 10, 0, 8, 1, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		simulate(t, func(n int) int {
			if len(data) == 0 {
				return 0
			}
			b := int(data[0])
			data = data[1:]
			return b % n
		})
	})
}
