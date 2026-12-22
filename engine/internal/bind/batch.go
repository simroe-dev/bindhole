package bind

import (
	"errors"
	"slices"
	"strings"
)

const maxBatch = 1000 // records in one batch, as in Route 53

// Change is one change of a batch. Its action says which of the other fields it
// has.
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

// about returns the records of a step: the one from before, and the new ones.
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

// batch is the state of a batch in the making.
type batch struct {
	z       Zone // a copy, so that the zone stays as it is if the batch fails
	steps   []step
	taken   map[int]int // the key of a record, and the change that is about it
	lastKey int
	now     int // the index of the change being made
	touched []touch
	deleted []Effect
}

// Apply makes all changes of a batch, or none. An ID in a change means the record
// as it was before the batch. Otherwise each change sees what the ones before it
// have done. It returns what the batch did.
func (z *Zone) Apply(changes []Change) ([]Effect, error) {
	if err := checkSize(changes); err != nil {
		return nil, err
	}
	b := z.newBatch()
	if err := b.prepare(changes); err != nil {
		return nil, err
	}
	if err := b.run(); err != nil {
		return nil, err
	}
	*z = b.z
	return b.effects(), nil
}

func checkSize(changes []Change) error {
	if len(changes) == 0 {
		return refuse(InvalidBatch, "The batch has no changes.")
	}
	n := 0
	for _, c := range changes {
		n += max(1, len(c.Records))
	}
	if n > maxBatch {
		return refuse(InvalidBatch, "A batch can change at most %d records.", maxBatch)
	}
	return nil
}

// newBatch returns a batch on a copy of the zone, with a key for each record.
func (z *Zone) newBatch() *batch {
	b := &batch{z: *z, taken: map[int]int{}, lastKey: len(z.records)}
	b.z.records = slices.Clone(z.records)
	for i := range b.z.records {
		b.z.records[i].key = i + 1
	}
	return b
}

// prepare checks every change against the zone as it was.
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

// stepFor checks the change with the index i.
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

// checkFields refuses a change that does not have the fields of its action.
func checkFields(c Change) error {
	a, ok := actions[c.Action]
	if !ok {
		return refuse(InvalidBatch, "Unknown action %q. Use create, replace, delete or upsert.", c.Action)
	}
	if a.id != (c.ID != "") || a.record != (c.Record != nil) || a.records != (len(c.Records) > 0) {
		return refuse(InvalidBatch, "The action %q needs %s, and no other field.", c.Action, a.needs)
	}
	return nil
}

// take returns the record with an ID, for the only change that may be about it.
func (b *batch) take(i int, id string) (record, error) {
	at, err := b.z.find(id)
	if err != nil {
		return record{}, err
	}
	old := b.z.records[at]
	if j, ok := b.taken[old.key]; ok {
		return record{}, refuse(InvalidBatch, "This record is in change %d already.", j+1)
	}
	b.taken[old.key] = i
	return old, nil
}

// nameType is a name and type, in the form that tells them apart.
type nameType struct{ name, rrtype string }

func nameTypeOf(rec record) nameType {
	return nameType{name: strings.ToLower(rec.name), rrtype: rec.Type}
}

// checkUpserts refuses upserts that do not state a whole set of records, and
// other changes that are about the records which an upsert states.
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
				return numbered(i, refuse(InvalidBatch,
					"Change %d states all %s records of %s, so no other change can be about them.",
					j+1, rec.Type, relative(rec.name, b.z.name)))
			}
		}
	}
	return nil
}

// checkSet refuses records that cannot be all of one name and type.
func checkSet(records []record) error {
	seen := map[string]bool{}
	for _, rec := range records {
		if !rec.shareTTL(records[0]) {
			return refuse(InvalidBatch, "The records of an upsert need the same name and type.")
		}
		if rec.ttl != records[0].ttl {
			return refuse(InvalidRecord, "The records of an upsert need the same TTL.")
		}
		if seen[rec.content()] {
			return refuse(InvalidBatch, "The upsert has the same record twice.")
		}
		seen[rec.content()] = true
	}
	return nil
}

// run makes every change, and then looks for records that are now twice.
func (b *batch) run() error {
	for i, s := range b.steps {
		b.now = i
		if err := b.do(s); err != nil {
			return numbered(i, err)
		}
	}
	return b.checkTwice()
}

// do makes one change.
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

// at returns the index of the record with a key.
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

// replace puts rec in place of the record with the index i.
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

// remove deletes the record with a key.
func (b *batch) remove(key int) error {
	i := b.at(key)
	old := b.z.records[i].Record
	if err := b.z.removeAt(i); err != nil {
		return err
	}
	b.deleted = append(b.deleted, Effect{Done: "deleted", Record: old})
	return nil
}

// upsert makes records the only ones of their name and type. Where it can, it
// keeps the lines of the old ones, with their comments.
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

// pair gives each record a partner among the old ones: first one that says the
// same, and else one that is left. It returns their indices, or -1 for none.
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

// checkTwice refuses the batch if a record that got new content is twice in the
// zone. It looks only now, so that the order of the changes does not matter.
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

// effects returns what the batch deleted, and then what it added and changed,
// as it is now.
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

// numbered says in an error which change it is about.
func numbered(i int, err error) error {
	refused, ok := errors.AsType[*Error](err)
	if !ok {
		return err
	}
	return refuse(refused.Key, "Change %d: %s", i+1, refused.Message)
}
