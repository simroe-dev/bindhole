package bind

import (
	"fmt"
	"slices"
	"testing"

	"bindhole/engine/internal/refusal"
)

// changeFunc makes a change from the zone, so that the tables can name records
// by the lines they print as.
type changeFunc func(t *testing.T, z *Zone) Change

func createOf(line string) changeFunc {
	return func(*testing.T, *Zone) Change { return Change{Action: "create", Record: new(rr(line))} }
}

func replaceOf(old, line string) changeFunc {
	return func(t *testing.T, z *Zone) Change {
		return Change{Action: "replace", ID: idOf(t, z, old), Record: new(rr(line))}
	}
}

func deleteOf(line string) changeFunc {
	return func(t *testing.T, z *Zone) Change { return Change{Action: "delete", ID: idOf(t, z, line)} }
}

func upsertOf(lines ...string) changeFunc {
	return func(*testing.T, *Zone) Change {
		c := Change{Action: "upsert"}
		for _, line := range lines {
			c.Records = append(c.Records, rr(line))
		}
		return c
	}
}

func build(t *testing.T, z *Zone, list []changeFunc) []Change {
	var changes []Change
	for _, f := range list {
		changes = append(changes, f(t, z))
	}
	return changes
}

func changes(list ...changeFunc) []changeFunc { return list }

func TestApply(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after string // without head
		changes       []changeFunc
	}{
		{"delete several",
			"www A 192.0.2.1 ; a\nwww A 192.0.2.2 ; b\nmail A 192.0.2.3\n",
			"www A 192.0.2.2 ; b\n",
			changes(deleteOf("www A 192.0.2.1"), deleteOf("mail A 192.0.2.3"))},
		{"delete the owner and its followers",
			"www A 192.0.2.1\n\tA 192.0.2.2\n\tTXT x\n",
			"www\tTXT x\n",
			changes(deleteOf("www A 192.0.2.1"), deleteOf("www A 192.0.2.2"))},
		{"one TTL for a set",
			"www 300 A 192.0.2.1 ; a\nwww 300 A 192.0.2.2\n",
			"www 60 A 192.0.2.1 ; a\nwww 60 A 192.0.2.2\n",
			changes(replaceOf("www 300 A 192.0.2.1", "www 60 A 192.0.2.1"),
				replaceOf("www 300 A 192.0.2.2", "www 60 A 192.0.2.2"))},
		{"swap two values",
			"w A 192.0.2.1 ; one\nw A 192.0.2.2 ; two\n",
			"w A 192.0.2.2 ; one\nw A 192.0.2.1 ; two\n",
			changes(replaceOf("w A 192.0.2.1", "w A 192.0.2.2"),
				replaceOf("w A 192.0.2.2", "w A 192.0.2.1"))},
		{"a CNAME for an A record",
			"www A 192.0.2.1\n",
			"www CNAME x\n",
			changes(createOf("www CNAME x.example.test."), deleteOf("www A 192.0.2.1"))},
		{"a new record sees what the changes before it did",
			"www A 192.0.2.1\n",
			"www 60 A 192.0.2.1\nwww 60 A 192.0.2.2\n",
			changes(replaceOf("www A 192.0.2.1", "www 60 A 192.0.2.1"), createOf("www A 192.0.2.2"))},
		{"upsert keeps lines",
			"www 300 A 192.0.2.1 ; keep\nwww 300 A 192.0.2.2 ; change\nmail A 192.0.2.9\n",
			"www 300 A 192.0.2.1 ; keep\nwww 300 A 192.0.2.3 ; change\nmail A 192.0.2.9\n",
			changes(upsertOf("www 300 A 192.0.2.3", "www 300 A 192.0.2.1"))},
		{"upsert with fewer",
			"www A 192.0.2.1\nwww A 192.0.2.2\n",
			"www A 192.0.2.2\n",
			changes(upsertOf("www A 192.0.2.2"))},
		{"upsert with more, and another TTL",
			"www A 192.0.2.1\n",
			"www 60 A 192.0.2.1\nwww 60 A 192.0.2.2\n",
			changes(upsertOf("www 60 A 192.0.2.1", "www 60 A 192.0.2.2"))},
		{"upsert without a TTL takes the default",
			"www 60 A 192.0.2.1\nwww 60 TXT x\n",
			"www A 192.0.2.1\nwww A 192.0.2.2\nwww 60 TXT x\n",
			changes(upsertOf("www A 192.0.2.1", "www A 192.0.2.2"))},
		{"upsert of a new name", "", "x\tIN\tA\t192.0.2.1\n", changes(upsertOf("x A 192.0.2.1"))},
		{"upsert of what is there",
			"www 300 A 192.0.2.1 ; x\n",
			"www 300 A 192.0.2.1 ; x\n",
			changes(upsertOf("WWW 300 A 192.0.2.1"))},
		{"two upserts",
			"a A 192.0.2.1\nb A 192.0.2.2\n",
			"a A 192.0.2.3\nb A 192.0.2.4\n",
			changes(upsertOf("a A 192.0.2.3"), upsertOf("b A 192.0.2.4"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			z := mustParse(t, head+tc.before)
			if _, err := z.Apply(build(t, z, tc.changes)); err != nil {
				t.Fatal(err)
			}
			if got, want := join(z.entries), head+tc.after; got != want {
				t.Errorf("--- got\n%s\n--- want\n%s", got, want)
			}
		})
	}
}

func TestApplyRefuses(t *testing.T) {
	const text = head + "www A 192.0.2.1\nmail A 192.0.2.2\nold A \\# 4 C0000201\n"
	var tooMany []changeFunc
	for i := range maxBatch + 1 {
		tooMany = append(tooMany, createOf(fmt.Sprintf("h%d A 192.0.2.1", i)))
	}
	is := func(c Change) changeFunc { return func(*testing.T, *Zone) Change { return c } }
	www := new(rr("www A 192.0.2.3"))

	for _, tc := range []struct {
		name         string
		changes      []changeFunc
		key, message string
	}{
		{"no changes", nil, refusal.InvalidBatch, "The batch has no changes."},
		{"an unknown action", changes(is(Change{Action: "rename"})),
			refusal.InvalidBatch, `Change 1: Unknown action "rename".`},
		{"a delete with a record", changes(is(Change{Action: "delete", ID: "x", Record: www})),
			refusal.InvalidBatch, `The action "delete" needs an id, and no other field.`},
		{"a create with an ID", changes(is(Change{Action: "create", ID: "x", Record: www})),
			refusal.InvalidBatch, `The action "create" needs a record, and no other field.`},
		{"an upsert without records", changes(is(Change{Action: "upsert", Records: []Record{}})),
			refusal.InvalidBatch, `The action "upsert" needs records, and no other field.`},
		{"no such record", changes(is(Change{Action: "replace", ID: "0-0", Record: www})),
			refusal.RecordNotFound, "Change 1: There is no such record."},
		{"a record deleted twice",
			changes(deleteOf("www A 192.0.2.1"), deleteOf("www A 192.0.2.1")),
			refusal.InvalidBatch, "Change 2: This record is in change 1 already."},
		{"a wrong address", changes(createOf("a A 192.0.2.7"), createOf("b A 300.0.0.1")),
			refusal.InvalidRecord, "Change 2: Wrong address"},
		{"a record that is there", changes(createOf("mail A 192.0.2.2")),
			refusal.RecordExists, "Change 1: The zone has this record already."},
		{"a record created twice", changes(createOf("a A 192.0.2.7"), createOf("a A 192.0.2.7")),
			refusal.RecordExists, "Change 2: The zone has this record already."},
		{"an upsert of two names", changes(upsertOf("a A 192.0.2.7", "b A 192.0.2.8")),
			refusal.InvalidBatch, "same name and type"},
		{"an upsert of two TTLs", changes(upsertOf("a 60 A 192.0.2.7", "a 90 A 192.0.2.8")),
			refusal.InvalidRecord, "need the same TTL"},
		{"an upsert with a record twice", changes(upsertOf("a A 192.0.2.7", "a A 192.0.2.7")),
			refusal.InvalidBatch, "same record twice"},
		{"two upserts of one set", changes(upsertOf("a A 192.0.2.7"), upsertOf("A A 192.0.2.8")),
			refusal.InvalidBatch, "states all A records of a"},
		{"a delete and an upsert of one set",
			changes(deleteOf("www A 192.0.2.1"), upsertOf("www A 192.0.2.7")),
			refusal.InvalidBatch, "Change 1: Change 2 states all A records of www"},
		{"a create and an upsert of one set",
			changes(upsertOf("www A 192.0.2.7"), createOf("www A 192.0.2.8")),
			refusal.InvalidBatch, "Change 2: Change 1 states all A records of www"},
		{"a replace that moves into an upserted set",
			changes(replaceOf("mail A 192.0.2.2", "www A 192.0.2.8"), upsertOf("www A 192.0.2.7")),
			refusal.InvalidBatch, "states all A records of www"},
		{"a read-only record", changes(upsertOf("old A 192.0.2.7")),
			refusal.RecordReadOnly, "Change 1: bindhole cannot edit this A record."},
		{"too many changes", tooMany, refusal.InvalidBatch, "at most 1000 records"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			z := mustParse(t, text)
			_, err := z.Apply(build(t, z, tc.changes))
			wantError(t, tc.name, err, tc.key, tc.message)
			if got := join(z.entries); got != text {
				t.Errorf("the zone changed:\n%s", got)
			}
		})
	}
}

func TestApplyEffects(t *testing.T) {
	const text = head + "a A 192.0.2.1\nb A 192.0.2.2\ns A 192.0.2.1\ns A 192.0.2.2\n"
	for _, tc := range []struct {
		name    string
		changes []changeFunc
		want    []string
	}{
		{"one of each",
			changes(deleteOf("a A 192.0.2.1"), replaceOf("b A 192.0.2.2", "b A 192.0.2.3"),
				createOf("c A 192.0.2.4")),
			[]string{"deleted a A 192.0.2.1", "changed b A 192.0.2.3", "added c A 192.0.2.4"}},
		{"an upsert", changes(upsertOf("s 60 A 192.0.2.3")),
			[]string{"deleted s A 192.0.2.2", "changed s 60 A 192.0.2.3"}},
		{"nothing to do", changes(upsertOf("s A 192.0.2.2", "s A 192.0.2.1")), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			z := mustParse(t, text)
			effects, err := z.Apply(build(t, z, tc.changes))
			if err != nil {
				t.Fatal(err)
			}
			checkEffects(t, z, effects, tc.want)
		})
	}
}

// checkEffects also checks that records still in the zone have their ID there.
func checkEffects(t *testing.T, z *Zone, effects []Effect, want []string) {
	t.Helper()
	var got []string
	for _, e := range effects {
		got = append(got, e.Done+" "+e.Record.String())
		if e.Done != "deleted" && e.Record.ID != idOf(t, z, e.Record.String()) {
			t.Errorf("%s has the old ID", e.Record)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// A failed batch must not leave anything behind in the zone, even when the first
// changes worked.
func TestApplyKeepsTheZone(t *testing.T) {
	z := mustParse(t, head+"www A 192.0.2.1\n")
	before := lines(z.Records("", ""))
	batch := build(t, z, changes(replaceOf("www A 192.0.2.1", "www 60 A 192.0.2.5"),
		createOf("mail A 192.0.2.2"), createOf("mail A 192.0.2.2")))
	_, err := z.Apply(batch)
	wantError(t, "a duplicate at the end", err, refusal.RecordExists, "Change 3:")
	wantLines(t, "after it", lines(z.Records("", "")), before)
	if _, err := z.Remove(idOf(t, z, "www A 192.0.2.1")); err != nil {
		t.Error(err)
	}
}
