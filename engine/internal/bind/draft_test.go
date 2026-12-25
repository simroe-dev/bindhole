package bind

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/statedir"
)

// oneByOne makes the changes of a batch with the check after each one.
func oneByOne(z *Zone, changes []Change) ([]Effect, error) {
	b := z.newBatch()
	if err := b.run(changes); err != nil {
		return nil, err
	}
	*z = b.z
	return b.effects(), nil
}

// odd has what makes places in a file hard to keep: names that carry over, an $ORIGIN, a
// second $TTL, parentheses, comments, and records without a class.
const odd = `$TTL 3600
@	IN	SOA	ns.example.net. admin (
		1 14400 3600 1209600 3600 )
	NS	ns.example.net.
www	300	A	192.0.2.1 ; first
	300	A	192.0.2.2
	IN	TXT	( "a"
		"b" ) ; two
$ORIGIN sub.example.test.
a	A	192.0.2.3
$TTL 60
b	A	192.0.2.4
	AAAA	2001:db8::1
`

// noTTL has no $TTL, so that a TTL carries over to the next record.
const noTTL = `@ 3600 IN SOA ns.example.net. admin 1 14400 3600 1209600 3600
@ NS ns.example.net.
www 300 A 192.0.2.1
mail A 192.0.2.2
ftp A 192.0.2.3
`

func randomChange(r *rand.Rand, z *Zone, used map[string]bool) Change {
	ttls := []*uint32{nil, new(uint32(300)), new(uint32(3600))}
	names := []string{"@", "www", "mail", "a.sub", "x.sub", "new", "*"}
	made := randomData(r)
	made.Name, made.TTL = names[r.IntN(len(names))], ttls[r.IntN(len(ttls))]
	records := z.Records("", "")
	old := records[r.IntN(len(records))]
	kind := r.IntN(4)
	if kind > 1 && used[old.ID] {
		kind = 0
	}
	switch kind {
	case 1:
		return Change{Action: "upsert", Records: []Record{made}}
	case 2:
		used[old.ID] = true
		return Change{Action: "delete", ID: old.ID}
	case 3:
		used[old.ID] = true
		return Change{Action: "replace", ID: old.ID, Record: &made}
	}
	return Change{Action: "create", Record: &made}
}

// randomData is the type and data of a record, of one of the types that are written
// differently. Most are addresses, which fit beside any other record.
func randomData(r *rand.Rand) Record {
	n := r.IntN(12)
	switch r.IntN(8) {
	case 0:
		return Record{Type: "TXT", Data: []string{fmt.Sprintf(`say "%d"; twice`, n), "(more)"}}
	case 1:
		return Record{Type: "MX", Data: []string{fmt.Sprint(n), "mail"}}
	case 2:
		return Record{Type: "CNAME", Data: []string{fmt.Sprintf("host%d", n)}}
	case 3:
		return Record{Type: "AAAA", Data: []string{fmt.Sprintf("2001:db8::%d", n)}}
	}
	return Record{Type: "A", Data: []string{fmt.Sprintf("192.0.2.%d", n)}}
}

// A batch reads the text only at its end. That must give the same as reading it after each
// change.
func TestDraftIsLikeOneByOne(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	accepted := 0
	for i := range 3000 {
		text := []string{odd, noTTL, head + "www A 192.0.2.1\n"}[i%3]
		fast, slow := mustParse(t, text), mustParse(t, text)
		used := map[string]bool{}
		var list []Change
		for range 1 + r.IntN(6) {
			list = append(list, randomChange(r, fast, used))
		}
		effects, fastErr := fast.Apply(list)
		want, slowErr := oneByOne(slow, list)
		if slowErr != nil {
			// The draft may meet another mistake first. It may also accept what only does not
			// work halfway, as Apply has checked the result.
			refused, ok := errors.AsType[*refusal.Error](slowErr)
			if fastErr == nil && (!ok || !strings.HasSuffix(refused.Message, "Make it by hand.")) {
				t.Fatalf("no error, want %v, for\n%s\nand %+v", slowErr, text, list)
			}
			continue
		}
		if fastErr != nil {
			t.Fatalf("got %v for\n%s\nand %+v", fastErr, text, list)
		}
		accepted++
		// Without $TTL, the draft may write a TTL that the record would have anyway.
		say := func(z *Zone) string { return join(z.entries) }
		if text == noTTL {
			say = func(z *Zone) string { return fmt.Sprint(z.lockedSets(anyLock(z))) }
		}
		if got, want := say(fast), say(slow); got != want {
			t.Fatalf("got\n%s\nwant\n%s\nfor %+v", got, want, list)
		}
		if text != noTTL && fmt.Sprint(effects) != fmt.Sprint(want) {
			t.Fatalf("%+v: got the effects %v, want %v", list, effects, want)
		}
	}
	if accepted < 300 {
		t.Errorf("only %d batches were accepted, so the test says little", accepted)
	}
}

// anyLock covers each name and type, as lockedSets then tells all records with their TTLs.
func anyLock(z *Zone) (locks []RecordLock) {
	for _, rec := range z.Records("", "") {
		locks = append(locks, RecordLock{Name: rec.Name, Type: rec.Type})
	}
	return locks
}

// A new zone gets its records in one step, in the order of adding them one by one.
func TestNewZoneIsLikeAdding(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 500 {
		records := []Record{rr("@ NS ns.example.net.")}
		for range r.IntN(12) {
			rec := *randomChange(r, mustParse(t, head), map[string]bool{"": true}).record()
			if rec.TTL != nil {
				rec.TTL = new(*rec.TTL + 1) // the default TTL could stand there or not
			}
			records = append(records, rec)
		}
		got, gotErr := newZone("example.test.", testSOA, 3600, records)
		slow, err := blankZone("example.test.")
		if err != nil {
			t.Fatal(err)
		}
		if err := slow.SetSOA(SOA{MName: "ns.example.net.", RName: "hostmaster", Refresh: 14400,
			Retry: 3600, Expire: 1209600, Minimum: 3600}, 3600); err != nil {
			t.Fatal(err)
		}
		var wantErr error
		for _, rec := range records {
			if _, wantErr = slow.Add(rec); wantErr != nil {
				break
			}
		}
		if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
			t.Fatalf("%v: got %v, want %v", records, gotErr, wantErr)
		}
		if gotErr == nil && join(got.entries) != join(slow.entries) {
			t.Fatalf("%v: got\n%s\nwant\n%s", records, join(got.entries), join(slow.entries))
		}
	}
}

// record is what the change creates, or something like it.
func (c Change) record() *Record {
	switch {
	case c.Record != nil:
		return c.Record
	case c.Records != nil:
		return &c.Records[0]
	}
	return new(rr("www A 192.0.2.77"))
}

// The time must not grow with the square of the number of records. The limit is far above
// what this takes, but far below the half minute that it once took.
func TestLargeZonesAreFast(t *testing.T) {
	const count, changed = 3000, 500
	records := []Record{rr("@ NS ns.example.net.")}
	for i := range count {
		records = append(records, rr(fmt.Sprintf("host%d A 192.0.2.%d", i, i%250)))
	}
	start := time.Now()
	z, err := newZone("example.test.", testSOA, 3600, records)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("a new zone with %d records takes %v", count, time.Since(start))
	var list []Change
	for i := range changed {
		rec := rr(fmt.Sprintf("more%d A 192.0.2.%d", i, i%250))
		list = append(list, Change{Action: "create", Record: &rec})
	}
	if _, err := z.Apply(list); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("it took %v", took)
	}
	t.Logf("with a batch of %d changes, %v", changed, time.Since(start))
}

// Someone has broken the file by hand: the history is what helps then.
func TestBrokenZone(t *testing.T) {
	s := testZones(t)
	newHistory(t, s, "example.test", mail)
	path := s.File("example.test")
	good := read(t, path)
	writeFile(t, path, good+"$GENERATE 1-9 host$ A 192.0.2.$\n")

	h, err := s.History("example.test", "")
	if err != nil {
		t.Fatal(err)
	}
	if h.Deleted || !strings.Contains(h.Broken, "$GENERATE is not supported") || len(h.Versions) != 1 {
		t.Fatalf("got %+v", h)
	}
	if v := h.Versions[0]; !v.Unreadable || v.Deletion || len(v.Added)+len(v.Removed) > 0 {
		t.Errorf("the version is %+v", v)
	}

	// A lock also holds against a restore.
	lock := []storedLock{{RecordLock: RecordLock{Name: "www", Type: "A"}}}
	if err := s.saveRecordLocks("example.test", lock); err != nil {
		t.Fatal(err)
	}
	records, serial := restored(t, s, "example.test", h.Versions[0].ID)
	wantLines(t, "the restored records", records, []string{www})
	if serial <= h.Versions[0].Serial {
		t.Errorf("the serial went from %d to %d", h.Versions[0].Serial, serial)
	}
	// The broken text is still in the backups.
	found := false
	for _, name := range files(t, s.StateDir.Path+"/backups") {
		found = found || strings.Contains(read(t, s.StateDir.Path+"/backups/"+name), "$GENERATE")
	}
	if !found {
		t.Error("the broken file is lost")
	}

	// But named may have its own idea of a zone with a journal.
	writeFile(t, path, "nonsense")
	writeFile(t, path+".jnl", "")
	_, err = s.Restore(t.Context(), "example.test", h.Versions[0].ID)
	wantError(t, "with a journal", err, refusal.ZoneUnsupported, "named has a journal")
}

func TestPendingSurvives(t *testing.T) {
	path := t.TempDir() + "/state/pending.json"
	p := statedir.NewPending(path)
	if err := errors.Join(p.Add(statedir.NeedsReload), p.Add(statedir.NeedsReconfig)); err != nil {
		t.Fatal(err)
	}
	p = statedir.NewPending(path)
	if got := p.Get(time.Time{}); got != statedir.NeedsReload {
		t.Errorf("after a restart of bindholed: %q", got)
	}
	if got := p.Get(time.Now().Add(time.Minute)); got != statedir.NeedsNothing {
		t.Errorf("after a restart of named: %q", got)
	}
	// A change during a reload may have come too late for it.
	if err := p.Done(statedir.NeedsReload, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := p.Get(time.Time{}); got != statedir.NeedsReload {
		t.Errorf("after an early reload: %q", got)
	}
	if err := p.Done(statedir.NeedsReload, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := statedir.NewPending(path).Get(time.Time{}); got != statedir.NeedsNothing {
		t.Errorf("after a reload: %q", got)
	}
}
