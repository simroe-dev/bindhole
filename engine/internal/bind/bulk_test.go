package bind

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"bindhole/engine/internal/refusal"
)

// switching has what BIND writes into a zone that it changes itself, and no last line end.
const switching = `$TTL 3600
@	IN	SOA	ns.example.net. admin 1 14400 3600 1209600 3600
	NS	ns.example.net.
$ORIGIN sub.example.test.
$TTL 60
a	A	192.0.2.3
$TTL 3600
$ORIGIN example.test.
mail	A	192.0.2.9
$ORIGIN deeper.example.test.
$TTL 30
b	A	192.0.2.4`

// served lists the records of a zone with the TTLs that BIND gives them.
func served(z *Zone) []string {
	list := make([]string, len(z.records))
	for i, rec := range z.records {
		list[i] = fmt.Sprint(rec.content(), " ", rec.ttl)
	}
	slices.Sort(list)
	return list
}

// Replacing sets in one step gives the records that one change after the other gives.
func TestReplaceSetsIsLikeChanging(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	compared := 0
	for i := range 2000 {
		text := []string{odd, noTTL, head + "www A 192.0.2.1\n", switching}[i%4]
		fast, slow := mustParse(t, text), mustParse(t, text)
		used := map[string]bool{}
		var list []Change
		for range 1 + r.IntN(8) {
			list = append(list, randomChange(r, fast, used))
		}
		if _, err := oneByOne(slow, list); err != nil {
			continue
		}
		have, want := groupRecords(fast.Records("", "")), groupRecords(slow.Records("", ""))
		err := fast.replaceSets(differingSets(have, want), want)
		if err != nil || !slices.Equal(served(fast), served(slow)) {
			t.Fatalf("%v: got\n%s\nwant the records of\n%s\nfor %+v",
				err, join(fast.entries), join(slow.entries), list)
		}
		// A cluster can change the default TTL in the same step.
		if slow.SetSOA(slow.SOA(), 900) == nil {
			if err := fast.SetSOA(fast.SOA(), 900); err != nil ||
				!slices.Equal(served(fast), served(slow)) {
				t.Fatalf("a new default: %v\n%s\n%s", err, join(fast.entries), join(slow.entries))
			}
		}
		compared++
	}
	if compared < 500 {
		t.Errorf("only %d changes were compared, so the test says little", compared)
	}
}

// What stays keeps its lines, and takes along the name that it had from a line that goes.
func TestReplaceSetsKeepsWhatStays(t *testing.T) {
	z := mustParse(t, `; my zone
$TTL 3600
@	IN	SOA	ns admin 1 14400 3600 1209600 3600
@	NS	ns
ns	A	192.0.2.53
; the web servers
www	300	A	192.0.2.1 ; first
	300	A	192.0.2.2 ; second
	TXT	"kept" ; keeps its name
mail	A	192.0.2.25 ; stays
$ORIGIN sub.example.test.
a	A	192.0.2.3
$TTL 60
b	A	192.0.2.4`)
	have := groupRecords(z.Records("", ""))
	want := groupRecords([]Record{rr("@ NS ns.example.test."), rr("ns A 192.0.2.53"),
		rr("www 300 A 192.0.2.11"), rr("www TXT kept"), rr("mail A 192.0.2.25"),
		rr("b.sub 60 A 192.0.2.4"), rr("new A 192.0.2.5")})

	if err := z.replaceSets(differingSets(have, want), want); err != nil {
		t.Fatal(err)
	}

	const wanted = `; my zone
$TTL 3600
@	IN	SOA	ns admin 1 14400 3600 1209600 3600
@	NS	ns
ns	A	192.0.2.53
; the web servers
www	TXT	"kept" ; keeps its name
mail	A	192.0.2.25 ; stays
$ORIGIN sub.example.test.
$TTL 60
b	A	192.0.2.4
$ORIGIN example.test.
$TTL 3600
new	IN	A	192.0.2.5
www	300	IN	A	192.0.2.11
`
	if got := join(z.entries); got != wanted {
		t.Errorf("got\n%s", got)
	}
}

func TestReplaceSetsLeavesReadOnlyRecords(t *testing.T) {
	z := mustParse(t, head+"www TYPE65534 \\# 0\n")
	have, want := groupRecords(z.Records("", "")), groupRecords([]Record{rr("@ NS ns.example.net.")})

	err := z.replaceSets(differingSets(have, want), want)

	if refused, ok := errors.AsType[*refusal.Error](err); !ok || refused.Key != refusal.RecordReadOnly {
		t.Errorf("got %v", err)
	}
}

// As many records as a server of a cluster can get at once. One change after the other
// takes minutes for them.
func TestManyRecordsAreSetFast(t *testing.T) {
	const count = 20_000
	records := []Record{rr("@ NS ns.example.net.")}
	for i := range count {
		records = append(records, rr(fmt.Sprintf("host%d A 10.0.%d.%d", i, i/250, i%250)))
	}
	z, err := newZone("example.test.", testSOA, 3600, records[:2])
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := z.SetRecords(records); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("it took %v", took)
	}
	if got := len(z.Records("", "")); got != count+1 {
		t.Errorf("the zone has %d records", got)
	}
	t.Logf("%d records into a small zone: %v", count, time.Since(start))
}
