package bind

import (
	"errors"
	"slices"
	"strings"

	"bindhole/engine/internal/refusal"
)

const maxBatch = 1000 // records in one batch, as in Route 53

// Change is one change of a batch; its action says which fields it has.
type Change struct {
	Action  string   `json:"action"`  // create, replace, delete or upsert
	ID      string   `json:"id"`      // of the record to replace or delete
	Record  *Record  `json:"record"`  // what to create, or to replace with
	Records []Record `json:"records"` // all records of a name and type, to upsert
}

// Effect is what a batch did to one record.
type Effect struct {
	Done   string // "added", "changed" or "deleted"
	Record Record
}

// actions says which fields each action has.
var actions = map[string]struct {
	id, record, records bool
	needs               string // for the error message
}{
	"create":  {record: true, needs: "a record"},
	"replace": {id: true, record: true, needs: "an id and a record"},
	"delete":  {id: true, needs: "an id"},
	"upsert":  {records: true, needs: "records"},
}

// step is a change that has been checked against the zone as it was before the
// batch.
type step struct {
	action  string
	old     record   // what a replace or a delete is about
	records []record // what a create, a replace or an upsert puts there
}

// about returns the records that a step is about, old and new.
func (s step) about() []record {
	if s.old.Type == "" {
		return s.records
	}
	return append([]record{s.old}, s.records...)
}

// touch is a record that the batch added or changed.
type touch struct {
	done   string
	key    int
	change int    // its index in the batch
	was    string // the content before, or "" for a new record
}

type batch struct {
	z       Zone // a copy, so that the zone stays as it is if the batch fails
	steps   []step
	taken   map[int]int // the key of a record, and the change that is about it
	lastKey int
	now     int // the index of the change being made
	touched []touch
	deleted []Effect
}

// Apply makes all changes or none. An ID means the record as it was before the
// batch; otherwise each change sees those before it.
func (z *Zone) Apply(changes []Change) ([]Effect, error) {
	if err := checkSize(changes); err != nil {
		return nil, err
	}
	return z.apply(changes)
}

// apply is Apply for changes of bindhole itself, which may be more than a request can have.
func (z *Zone) apply(changes []Change) ([]Effect, error) {
	b := z.newBatch()
	if err := b.runDraft(changes); errors.Is(err, errUnsure) {
		b = z.newBatch() // slower, but it finds the change that the file does not allow
		if err := b.run(changes); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	*z = b.z
	return b.effects(), nil
}

var errUnsure = errors.New("the text does not give the records that the batch expects")

// runDraft checks the text only once, after all changes.
func (b *batch) runDraft(changes []Change) error {
	b.z.draft = true
	if err := b.run(changes); err != nil {
		return err
	}
	b.z.draft = false
	if b.z.finish(&edit{b.z.entries, b.z.records, b.z.defaultTTL}) != nil {
		return errUnsure
	}
	return nil
}

func checkSize(changes []Change) error {
	if len(changes) == 0 {
		return refusal.New(refusal.InvalidBatch, "The batch has no changes.")
	}
	n := 0
	for _, c := range changes {
		n += max(1, len(c.Records))
	}
	if n > maxBatch {
		return refusal.New(refusal.InvalidBatch, "A batch can change at most %d records.", maxBatch)
	}
	return nil
}

func (z *Zone) newBatch() *batch {
	b := &batch{z: *z, taken: map[int]int{}, lastKey: len(z.records)}
	b.z.records = slices.Clone(z.records)
	for i := range b.z.records {
		b.z.records[i].key = i + 1
	}
	return b
}

func (b *batch) prepare(changes []Change) error {
	for i, c := range changes {
		s, err := b.stepFor(i, c)
		if err != nil {
			return numbered(i, err)
		}
		b.steps = append(b.steps, s)
	}
	return b.checkUpserts()
}

func (b *batch) stepFor(i int, c Change) (step, error) {
	if err := checkFields(c); err != nil {
		return step{}, err
	}
	s := step{action: c.Action}
	if c.ID != "" {
		old, err := b.take(i, c.ID)
		if err != nil {
			return step{}, err
		}
		s.old = old
	}
	input := c.Records
	if c.Record != nil {
		input = []Record{*c.Record}
	}
	for _, r := range input {
		rec, err := b.z.check(r, s.old)
		if err != nil {
			return step{}, err
		}
		s.records = append(s.records, rec)
	}
	return s, nil
}

func checkFields(c Change) error {
	a, ok := actions[c.Action]
	if !ok {
		return refusal.New(refusal.InvalidBatch, "Unknown action %q. Use create, replace, delete or upsert.", c.Action)
	}
	if a.id != (c.ID != "") || a.record != (c.Record != nil) || a.records != (len(c.Records) > 0) {
		return refusal.New(refusal.InvalidBatch, "The action %q needs %s, and no other field.", c.Action, a.needs)
	}
	return nil
}

// take claims a record, as only one change may be about it.
func (b *batch) take(i int, id string) (record, error) {
	at, err := b.z.find(id)
	if err != nil {
		return record{}, err
	}
	old := b.z.records[at]
	if j, ok := b.taken[old.key]; ok {
		return record{}, refusal.New(refusal.InvalidBatch, "This record is in change %d already.", j+1)
	}
	b.taken[old.key] = i
	return old, nil
}

// nameType keys records by name, in lower case, and type.
type nameType struct{ name, rrtype string }

func nameTypeOf(rec record) nameType {
	return nameType{name: strings.ToLower(rec.name), rrtype: rec.Type}
}

// checkUpserts makes sure that each upsert states a whole set, which no other
// change touches.
func (b *batch) checkUpserts() error {
	upserts := map[nameType]int{}
	for i, s := range b.steps {
		if s.action != "upsert" {
			continue
		}
		if err := checkSet(s.records); err != nil {
			return numbered(i, err)
		}
		upserts[nameTypeOf(s.records[0])] = i
	}
	for i, s := range b.steps {
		for _, rec := range s.about() {
			if j, ok := upserts[nameTypeOf(rec)]; ok && j != i {
				return numbered(i, refusal.New(refusal.InvalidBatch,
					"Change %d states all %s records of %s, so no other change can be about them.",
					j+1, rec.Type, relative(rec.name, b.z.name)))
			}
		}
	}
	return nil
}

func checkSet(records []record) error {
	seen := map[string]bool{}
	for _, rec := range records {
		if !rec.shareTTL(records[0]) {
			return refusal.New(refusal.InvalidBatch, "The records of an upsert need the same name and type.")
		}
		if rec.ttl != records[0].ttl {
			return refusal.New(refusal.InvalidRecord, "The records of an upsert need the same TTL.")
		}
		if seen[rec.content()] {
			return refusal.New(refusal.InvalidBatch, "The upsert has the same record twice.")
		}
		seen[rec.content()] = true
	}
	return nil
}

func (b *batch) run(changes []Change) error {
	if err := b.prepare(changes); err != nil {
		return err
	}
	for i, s := range b.steps {
		b.now = i
		if err := b.do(s); err != nil {
			return numbered(i, err)
		}
	}
	return b.checkTwice()
}

func (b *batch) do(s step) error {
	switch s.action {
	case "create":
		return b.create(s.records[0])
	case "replace":
		return b.replace(b.at(s.old.key), s.records[0])
	case "delete":
		return b.remove(s.old.key)
	}
	return b.upsert(s.records)
}

func (b *batch) at(key int) int {
	return slices.IndexFunc(b.z.records, func(rec record) bool { return rec.key == key })
}

func (b *batch) create(rec record) error {
	b.lastKey++
	rec.key = b.lastKey
	if _, err := b.z.insert(rec); err != nil {
		return err
	}
	b.touched = append(b.touched, touch{done: "added", key: rec.key, change: b.now})
	return nil
}

func (b *batch) replace(i int, rec record) error {
	old := b.z.records[i]
	if err := b.z.put(i, rec); err != nil {
		return err
	}
	b.touched = append(b.touched, touch{
		done:   "changed",
		key:    old.key,
		change: b.now,
		was:    old.content(),
	})
	return nil
}

func (b *batch) remove(key int) error {
	i := b.at(key)
	old := b.z.records[i].Record
	if err := b.z.removeAt(i); err != nil {
		return err
	}
	b.deleted = append(b.deleted, Effect{Done: "deleted", Record: old})
	return nil
}

// upsert replaces all records of a name and type, reusing their lines so that
// comments survive.
func (b *batch) upsert(records []record) error {
	var old []record
	for _, rec := range b.z.records {
		if rec.shareTTL(records[0]) {
			old = append(old, rec)
		}
	}
	if i := slices.IndexFunc(old, func(rec record) bool { return rec.ReadOnly }); i >= 0 {
		return errRecordReadOnly(old[i].Type)
	}
	partners := pair(records, old)
	for j, rec := range old {
		if !slices.Contains(partners, j) {
			if err := b.remove(rec.key); err != nil {
				return err
			}
		}
	}
	for i, rec := range records {
		if j := partners[i]; j >= 0 && (old[j].content() != rec.content() || old[j].ttl != rec.ttl) {
			if err := b.replace(b.at(old[j].key), rec); err != nil {
				return err
			}
		}
	}
	for i, rec := range records {
		if partners[i] < 0 {
			if err := b.create(rec); err != nil {
				return err
			}
		}
	}
	return nil
}

// pair matches records to old ones, equal ones first, and returns -1 for none.
func pair(records, old []record) []int {
	partners := make([]int, len(records))
	used := make([]bool, len(old))
	take := func(fits func(record) bool) int {
		for j, rec := range old {
			if !used[j] && fits(rec) {
				used[j] = true
				return j
			}
		}
		return -1
	}
	for i, rec := range records {
		content := rec.content()
		partners[i] = take(func(o record) bool { return o.content() == content })
	}
	for i := range records {
		if partners[i] < 0 {
			partners[i] = take(func(record) bool { return true })
		}
	}
	return partners
}

// checkTwice runs after all changes, so their order does not matter: no record
// with new content may be in the zone twice.
func (b *batch) checkTwice() error {
	count := map[string]int{}
	for _, rec := range b.z.records {
		count[rec.content()]++
	}
	for _, t := range slices.Backward(b.touched) {
		rec := b.z.records[b.at(t.key)]
		if content := rec.content(); content != t.was && count[content] > 1 {
			return numbered(t.change, errRecordExists())
		}
	}
	return nil
}

func (b *batch) effects() []Effect {
	done := map[int]string{}
	for _, t := range b.touched {
		done[t.key] = t.done
	}
	effects := b.deleted
	for _, rec := range b.z.records {
		if what, ok := done[rec.key]; ok {
			effects = append(effects, Effect{Done: what, Record: rec.Record})
		}
	}
	return effects
}

// numbered tells the user which change an error is about.
func numbered(i int, err error) error {
	refused, ok := errors.AsType[*refusal.Error](err)
	if !ok {
		return err
	}
	return refusal.New(refused.Key, "Change %d: %s", i+1, refused.Message)
}
