package bind

import (
	"bytes"
	"maps"
	"slices"
	"strconv"
	"strings"

	"bindhole/engine/internal/refusal"
)

// Add puts a new record into the zone. BIND serves records with the same name
// and type with one TTL, and which one depends on their order. So a given TTL
// goes to the others too; without one, the record takes theirs.
func (z *Zone) Add(r Record) (Record, error) {
	rec, err := z.check(r, record{})
	if err != nil {
		return Record{}, err
	}
	if z.has(rec) {
		return Record{}, errRecordExists()
	}
	i, err := z.insert(rec)
	if err != nil {
		return Record{}, err
	}
	return z.records[i].Record, nil
}

func (z *Zone) insert(rec record) (int, error) {
	ed := z.begin()
	if i := slices.IndexFunc(z.records, rec.shareTTL); i >= 0 && rec.TTL == nil {
		rec.TTL, rec.ttl = z.records[i].TTL, z.records[i].ttl
	} else {
		z.spreadTTL(ed, rec)
	}
	i := z.placeFor(rec)
	before := z.records[i]
	rec.origin, rec.ttlBefore, rec.ttlAfter = before.origin, int64(before.ttlAfter), before.ttlAfter
	words := ed.open(before.entry)
	if last := &words[len(words)-1]; !strings.HasSuffix(last.gap, "\n") {
		last.gap += z.lineEnd // the file's last line had no newline
	}
	ed.entries = slices.Insert(ed.entries, before.entry+1, z.newEntry(before, rec))
	ed.records = slices.Insert(ed.records, i+1, rec)
	return i + 1, z.finish(ed)
}

// Replace changes a record. Like Add, it gives its TTL to those with the same
// name and type.
func (z *Zone) Replace(id string, r Record) (Record, error) {
	i, err := z.find(id)
	if err != nil {
		return Record{}, err
	}
	old := z.records[i]
	rec, err := z.check(r, old)
	if err != nil {
		return Record{}, err
	}
	if rec.content() != old.content() && z.has(rec) {
		return Record{}, errRecordExists()
	}
	if err := z.put(i, rec); err != nil {
		return Record{}, err
	}
	return z.records[i].Record, nil
}

func (z *Zone) put(i int, rec record) error {
	old := z.records[i]
	rec.key, rec.origin = old.key, old.origin
	rec.ttlBefore, rec.ttlAfter = old.ttlBefore, old.ttlAfter
	ed := z.begin()
	if rec.ttl != old.ttl || !rec.shareTTL(old) {
		z.spreadTTL(ed, rec)
	}
	ed.entries[old.entry].words = z.rewrite(old, rec)
	ed.records[i] = rec
	if !strings.EqualFold(rec.name, old.name) {
		z.passOwner(ed, i)
	}
	return z.finish(ed)
}

// Remove deletes a record and returns it.
func (z *Zone) Remove(id string) (Record, error) {
	i, err := z.find(id)
	if err != nil {
		return Record{}, err
	}
	old := z.records[i].Record
	if err := z.removeAt(i); err != nil {
		return Record{}, err
	}
	return old, nil
}

func (z *Zone) removeAt(i int) error {
	old := z.records[i]
	ed := z.begin()
	if i == 0 || !strings.EqualFold(z.records[i-1].name, old.name) {
		z.passOwner(ed, i)
	}
	ed.entries = slices.Delete(ed.entries, old.entry, old.entry+1)
	ed.records = slices.Delete(ed.records, i, i+1)
	return z.finish(ed)
}

// SetSOA changes the SOA record and the default TTL.
func (z *Zone) SetSOA(soa SOA, defaultTTL uint32) error {
	if defaultTTL > maxTTL {
		return refusal.New(refusal.InvalidZone, "The default TTL must not be more than %d.", maxTTL)
	}
	i := z.soa()
	old := z.records[i]
	data := []string{soa.MName, soa.RName}
	for _, n := range []uint32{soa.Serial, soa.Refresh, soa.Retry, soa.Expire, soa.Minimum} {
		data = append(data, strconv.FormatUint(uint64(n), 10))
	}
	rec, err := z.check(Record{Name: old.Name, TTL: old.TTL, Type: old.Type, Data: data}, old)
	if err != nil {
		return refusal.New(refusal.InvalidZone, "%v", err)
	}
	ed := z.begin()
	ed.entries[old.entry].words = z.rewrite(old, rec)
	ed.records[i] = rec

	ed.defaultTTL = defaultTTL
	for j := range ed.records {
		if ed.records[j].TTL == nil {
			ed.records[j].ttl = defaultTTL
		}
	}
	// Without $TTL or an SOA TTL, the SOA minimum is the default TTL: a new
	// minimum would change every record that has none of its own.
	without := z.defaultTTL
	if old.ttlAt == 0 && old.ttlBefore < 0 && !z.hasTTL {
		without = soa.Minimum
	}
	if without != defaultTTL {
		z.setDefaultTTL(ed, defaultTTL)
	}
	return z.finish(ed)
}

// edit is a change in the making: the text that it leads to, and the records
// that this text should have.
type edit struct {
	entries    []entry
	records    []record
	defaultTTL uint32
}

func (z *Zone) begin() *edit {
	return &edit{slices.Clone(z.entries), slices.Clone(z.records), z.defaultTTL}
}

// open copies the words of an entry: the zone must not change if the edit
// fails.
func (ed *edit) open(i int) []word {
	ed.entries[i].words = slices.Clone(ed.entries[i].words)
	return ed.entries[i].words
}

// finish takes the edit only if reading the new text gives exactly the expected
// records, as a record can depend on the lines before it.
func (z *Zone) finish(ed *edit) error {
	if z.draft {
		z.settle(ed)
		return nil
	}
	next, err := parseZone(z.name, join(ed.entries))
	same := func(a, b record) bool {
		return a.content() == b.content() && (a.ttl == b.ttl || a.Type == "SOA")
	}
	if err != nil || next.defaultTTL != ed.defaultTTL || !slices.EqualFunc(next.records, ed.records, same) {
		return refusal.New(refusal.ZoneUnsupported, "The way this zone file is written, the change would affect other records, too. "+
			"Make it by hand.")
	}
	for i := range next.records {
		next.records[i].key = ed.records[i].key
	}
	*z = *next
	return nil
}

// settle takes the edit without reading the whole text again, which would take too long after
// each change of a batch. finish then has to check the text at the end, and notices if the
// file is so unusual that the places noted here are wrong.
func (z *Zone) settle(ed *edit) {
	at := 0
	for i := range ed.records {
		for !ed.entries[at].isRecord() {
			at++
		}
		rec, words := &ed.records[i], ed.entries[at].words
		same := rec.typeAt > 0 && &words[0] == &z.entries[rec.entry].words[0]
		rec.entry = at
		at++
		if same {
			continue
		}
		places := record{origin: rec.origin}
		_, _ = places.readFields(words) // bindhole wrote them, and finish checks the text
		rec.classAt, rec.ttlAt, rec.typeAt = places.classAt, places.ttlAt, places.typeAt
		rec.TTL = nil
		if rec.ttlAt > 0 || rec.ttl != ed.defaultTTL {
			rec.TTL = new(rec.ttl)
		}
	}
	z.entries, z.records, z.defaultTTL = ed.entries, ed.records, ed.defaultTTL
}

func errRecordExists() *refusal.Error {
	return refusal.New(refusal.RecordExists, "The zone has this record already.")
}

// check turns user input into a record. What old already has is accepted, as
// BIND accepts it, however unusual.
func (z *Zone) check(r Record, old record) (record, error) {
	rec := record{name: old.name, ttl: z.defaultTTL}
	rec.Type, rec.TTL, rec.Data = strings.ToUpper(r.Type), r.TTL, slices.Clone(r.Data)
	if old.Name == "" || r.Name != old.Name {
		name, err := checkOwner(r.Name, z.name)
		if err != nil {
			return record{}, refusal.New(refusal.InvalidRecord, "Wrong name: %v.", err)
		}
		rec.name = name
	}
	if r.TTL != nil {
		if *r.TTL > maxTTL {
			return record{}, refusal.New(refusal.InvalidRecord, "The TTL must not be more than %d.", maxTTL)
		}
		rec.ttl = *r.TTL
	}

	if fields[rec.Type] == nil || rec.Type == "SOA" && old.Type != "SOA" {
		known := slices.DeleteFunc(slices.Sorted(maps.Keys(fields)), func(t string) bool { return t == "SOA" })
		return record{}, refusal.New(refusal.InvalidRecord, "bindhole cannot write records of the type %q, only %s.",
			r.Type, strings.Join(known, ", "))
	}
	if rec.Type == "TXT" {
		rec.Data = nil
		for _, value := range r.Data {
			rec.Data = append(rec.Data, splitText(value)...)
		}
	}
	list := fieldsOf(rec.Type, len(rec.Data))
	if list == nil {
		var labels []string
		for _, f := range fields[rec.Type] {
			labels = append(labels, f.label)
		}
		return record{}, refusal.New(refusal.InvalidRecord, "The data of %s records are: %s.", rec.Type, strings.Join(labels, ", "))
	}
	sameShape := rec.Type == old.Type && len(rec.Data) == len(old.Data)
	for i, f := range list {
		if sameShape && rec.Data[i] == old.Data[i] {
			continue
		}
		value, err := f.kind.check(rec.Data[i], z.name)
		if err != nil {
			return record{}, refusal.New(refusal.InvalidRecord, "Wrong %s: %v.", f.label, err)
		}
		rec.Data[i] = value
	}
	if rec.Type != old.Type || !slices.Equal(rec.Data, old.Data) {
		if err := checkDigest(rec); err != nil {
			return record{}, err
		}
	}
	return rec, nil
}

func (z *Zone) has(rec record) bool {
	content := rec.content()
	return slices.ContainsFunc(z.records, func(r record) bool { return r.content() == content })
}

func (z *Zone) find(id string) (int, error) {
	i := slices.IndexFunc(z.records, func(rec record) bool { return rec.ID == id && rec.Type != "SOA" })
	if i < 0 {
		return 0, refusal.New(refusal.RecordNotFound, "There is no such record. If there was one, it has changed in the meantime.")
	}
	if z.records[i].ReadOnly {
		return 0, errRecordReadOnly(z.records[i].Type)
	}
	return i, nil
}

func errRecordReadOnly(rrtype string) *refusal.Error {
	return refusal.New(refusal.RecordReadOnly, "bindhole cannot edit this %s record. Change it by hand.", rrtype)
}

// shareTTL tells whether BIND serves both records with the same TTL.
func (rec record) shareTTL(other record) bool {
	return strings.EqualFold(rec.name, other.name) && rec.Type == other.Type
}

func (z *Zone) spreadTTL(ed *edit, rec record) {
	for i, old := range z.records {
		if rec.shareTTL(old) && rec.ttl != old.ttl {
			ed.records[i].TTL, ed.records[i].ttl = rec.TTL, rec.ttl
			ed.entries[old.entry].words = z.rewrite(old, ed.records[i])
		}
	}
}

// passOwner keeps a nameless next record's name when this one goes or is
// renamed.
func (z *Zone) passOwner(ed *edit, i int) {
	if i+1 < len(z.records) && z.inheritsOwner(i+1) {
		next := z.records[i+1]
		ed.open(next.entry)[0].put(relative(z.records[i].name, next.origin))
	}
}

func (z *Zone) inheritsOwner(i int) bool {
	return z.entries[z.records[i].entry].words[0].text == ""
}

// placeFor returns the record that a new one goes after: preferably the last
// with its name and type, then with its name, then where $ORIGIN fits best.
func (z *Zone) placeFor(rec record) int {
	best, place := 0, 0
	for i, r := range z.records {
		score := 0
		switch {
		case rec.shareTTL(r):
			score = 1 << 20
		case strings.EqualFold(rec.name, r.name):
			score = 1 << 19
		case i+1 < len(z.records) && z.inheritsOwner(i+1):
			continue // the next record would get the wrong name
		case relative(rec.name, r.origin) != rec.name:
			score = len(r.origin)
		}
		if score >= best {
			best, place = score, i
		}
	}
	return place
}

// newEntry lays rec out like the record before it.
func (z *Zone) newEntry(before, rec record) entry {
	model := z.entries[before.entry].words
	like := func(i int) word { return word{model[i].text, blanks(model[i].gap)} }

	owner := like(0)
	if owner.text != "" || !strings.EqualFold(rec.name, before.name) {
		owner.put(relative(rec.name, before.origin))
	}
	words := []word{owner}
	if before.classAt > 0 {
		words = append(words, like(before.classAt))
	}
	rrtype := like(before.typeAt)
	rrtype.put(rec.Type)
	words = append(words, rrtype)
	for _, text := range rec.write(before.origin) {
		words = append(words, word{text, " "})
	}
	words[len(words)-1].gap = z.lineEnd
	if rec.TTL != nil || before.ttlAfter != z.defaultTTL {
		words = insertTTL(words, rec.ttl)
	}
	return entry{words: words}
}

// rewrite keeps the spelling of the words that stay.
func (z *Zone) rewrite(old, rec record) []word {
	words := slices.Clone(z.entries[old.entry].words)

	// Back to front, as a step can change the number of words.
	if rec.Type != old.Type || !slices.Equal(rec.Data, old.Data) {
		words = rewriteData(words, old, rec)
	}
	if rec.Type != old.Type {
		words[old.typeAt].put(rec.Type)
	}
	if rec.ttl != old.ttl || (rec.TTL == nil) != (old.TTL == nil) {
		switch own := rec.TTL != nil || old.ttlBefore != int64(z.defaultTTL); {
		case own && old.ttlAt > 0:
			words[old.ttlAt].put(strconv.FormatUint(uint64(rec.ttl), 10))
		case own:
			words = insertTTL(words, rec.ttl)
		case old.ttlAt > 0:
			words = removeTTL(words, old.ttlAt)
		}
	}
	if rec.name != old.name {
		words[0].put(relative(rec.name, old.origin))
	}
	return words
}

// rewriteData flattens the record to one line if the number of words changes,
// or a value took several.
func rewriteData(words []word, old, rec record) []word {
	texts := rec.write(old.origin)
	data := words[old.typeAt+1:]
	if len(texts) == len(data) && len(old.Data) == len(data) {
		for i, text := range texts {
			if rec.Type != old.Type || rec.Data[i] != old.Data[i] {
				data[i].put(text)
			}
		}
		return words
	}
	flatten(words)
	end := words[len(words)-1].gap
	words = words[:old.typeAt+1]
	for _, text := range texts {
		words = append(words, word{text, " "})
	}
	words[len(words)-1].gap = end
	return words
}

func (rec *record) write(origin string) []string {
	var words []string
	for i, f := range fieldsOf(rec.Type, len(rec.Data)) {
		words = append(words, f.kind.write(rec.Data[i], origin))
	}
	return words
}

// put keeps columns made with spaces aligned.
func (w *word) put(text string) {
	rest := strings.TrimLeft(w.gap, " ")
	if spaces := len(w.gap) - len(rest); spaces > 1 && !strings.HasPrefix(rest, "\t") {
		w.gap = strings.Repeat(" ", max(1, len(w.text)+spaces-len(text))) + rest
	}
	w.text = text
}

// blanks keeps a gap that only aligns; others become one space.
func blanks(gap string) string {
	if gap == "" || strings.Trim(gap, " \t") != "" {
		return " "
	}
	return gap
}

func insertTTL(words []word, ttl uint32) []word {
	text := strconv.FormatUint(uint64(ttl), 10)
	gap, after := words[0].gap, " "
	switch {
	case strings.Contains(gap, "\t"):
		after = "\t"
	case strings.Trim(gap, " ") == "" && len(gap) > len(text)+1: // there is room for it
		words[0].gap = gap[:len(gap)-len(text)-1]
	}
	return slices.Insert(words, 1, word{text, after})
}

func removeTTL(words []word, i int) []word {
	if gap := words[i].gap; strings.Trim(gap, " \t") != "" {
		words[i-1].gap += gap // keep its comment or parenthesis
	}
	return slices.Delete(words, i, i+1)
}

// flatten puts a record on one line and moves its comments behind it.
func flatten(words []word) {
	last := len(words) - 1
	var comments strings.Builder
	for i := range last {
		comments.WriteString(commentsIn(words[i].gap))
		words[i].gap = blanks(words[i].gap)
	}
	words[last].gap = comments.String() + withoutParentheses(words[last].gap)
}

func commentsIn(gap string) string {
	var comments strings.Builder
	for line := range strings.Lines(gap) {
		if _, comment, ok := strings.Cut(line, ";"); ok {
			comments.WriteString(" ;" + strings.TrimRight(comment, "\r\n"))
		}
	}
	return comments.String()
}

func withoutParentheses(gap string) string {
	var end []byte // bytes, not runes: comments may not be UTF-8
	comment := false
	for _, c := range []byte(gap) {
		switch {
		case c == ';':
			comment = true
		case c == '\n':
			comment = false
		case !comment && (c == '(' || c == ')'):
			end = bytes.TrimRight(end, " \t")
			continue
		}
		end = append(end, c)
	}
	return string(end)
}

// setDefaultTTL changes every $TTL that sets the default. A file that BIND wrote
// has several, and goes back to the default after each exception.
func (z *Zone) setDefaultTTL(ed *edit, ttl uint32) {
	text := strconv.FormatUint(uint64(ttl), 10)
	if !z.hasTTL {
		first := slices.IndexFunc(ed.entries, func(e entry) bool { return len(e.words) > 1 })
		ed.entries = slices.Insert(ed.entries, first, entry{words: []word{{"$TTL", " "}, {text, z.lineEnd}}})
		return
	}
	for i, e := range z.entries {
		if strings.EqualFold(e.words[0].text, "$TTL") {
			if n, _ := parseTTL(e.words[1].text); n == z.defaultTTL {
				ed.open(i)[1].put(text)
			}
		}
	}
}
