package bind

import (
	"bytes"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Add puts a new record into the zone and returns it in its final form.
//
// BIND serves all records with the same name and type with one TTL. If they
// differ, it depends on their order in the file which one that is. So a TTL
// given here goes to the others as well. Without one, the new record takes
// theirs.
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

// insert writes a new record into the zone and returns its index. If it has no
// TTL of its own, it takes that of the records with the same name and type.
func (z *Zone) insert(rec record) (int, error) {
	ed := z.begin()
	if i := slices.IndexFunc(z.records, rec.shareTTL); i >= 0 && rec.TTL == nil {
		rec.TTL, rec.ttl = z.records[i].TTL, z.records[i].ttl
	} else {
		z.spreadTTL(ed, rec)
	}
	i := z.placeFor(rec)
	before := z.records[i]
	words := ed.open(before.entry)
	if last := &words[len(words)-1]; !strings.HasSuffix(last.gap, "\n") {
		last.gap += z.lineEnd // the last line of the file
	}
	ed.entries = slices.Insert(ed.entries, before.entry+1, z.newEntry(before, rec))
	ed.records = slices.Insert(ed.records, i+1, rec)
	return i + 1, z.finish(ed)
}

// Replace changes a record and returns it in its final form. The TTL goes to
// the records with the same name and type, too.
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

// put writes rec in place of the record with the index i.
func (z *Zone) put(i int, rec record) error {
	old := z.records[i]
	rec.key = old.key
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

// removeAt deletes the record with the index i.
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
		return refuse(InvalidZone, "The default TTL must not be more than %d.", maxTTL)
	}
	i := z.soa()
	old := z.records[i]
	data := []string{soa.MName, soa.RName}
	for _, n := range []uint32{soa.Serial, soa.Refresh, soa.Retry, soa.Expire, soa.Minimum} {
		data = append(data, strconv.FormatUint(uint64(n), 10))
	}
	rec, err := z.check(Record{Name: old.Name, TTL: old.TTL, Type: old.Type, Data: data}, old)
	if err != nil {
		return refuse(InvalidZone, "%v", err)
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
	// In a file without $TTL, the default is the TTL of the SOA record, or its
	// last field if it has none. Then a new value there would change them all.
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

// open returns the words of an entry for changes. They are a copy, because the
// zone must stay as it is if the edit fails.
func (ed *edit) open(i int) []word {
	ed.entries[i].words = slices.Clone(ed.entries[i].words)
	return ed.entries[i].words
}

// finish makes the edit the new content of the zone. A record can depend on the
// lines before it. So finish reads the new text and only takes it if exactly
// the expected records come out.
func (z *Zone) finish(ed *edit) error {
	next, err := parseZone(z.name, join(ed.entries))
	same := func(a, b record) bool {
		return a.content() == b.content() && (a.ttl == b.ttl || a.Type == "SOA")
	}
	if err != nil || next.defaultTTL != ed.defaultTTL || !slices.EqualFunc(next.records, ed.records, same) {
		return refuse(ZoneUnsupported, "The way this zone file is written, the change would affect other records, too. "+
			"Make it by hand.")
	}
	for i := range next.records {
		next.records[i].key = ed.records[i].key
	}
	*z = *next
	return nil
}

func errRecordExists() *Error {
	return refuse(RecordExists, "The zone has this record already.")
}

// check turns the input of a user into a record of this zone. It accepts all
// that old has already: BIND did so, too, even if it is unusual.
func (z *Zone) check(r Record, old record) (record, error) {
	rec := record{name: old.name, ttl: z.defaultTTL}
	rec.Type, rec.TTL, rec.Data = strings.ToUpper(r.Type), r.TTL, slices.Clone(r.Data)
	if old.Name == "" || r.Name != old.Name {
		name, err := checkOwner(r.Name, z.name)
		if err != nil {
			return record{}, refuse(InvalidRecord, "Wrong name: %v.", err)
		}
		rec.name = name
	}
	if r.TTL != nil {
		if *r.TTL > maxTTL {
			return record{}, refuse(InvalidRecord, "The TTL must not be more than %d.", maxTTL)
		}
		rec.ttl = *r.TTL
	}

	if fields[rec.Type] == nil || rec.Type == "SOA" && old.Type != "SOA" {
		known := slices.DeleteFunc(slices.Sorted(maps.Keys(fields)), func(t string) bool { return t == "SOA" })
		return record{}, refuse(InvalidRecord, "bindhole cannot write records of the type %q, only %s.",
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
		return record{}, refuse(InvalidRecord, "The data of %s records are: %s.", rec.Type, strings.Join(labels, ", "))
	}
	sameShape := rec.Type == old.Type && len(rec.Data) == len(old.Data)
	for i, f := range list {
		if sameShape && rec.Data[i] == old.Data[i] {
			continue
		}
		value, err := f.kind.check(rec.Data[i], z.name)
		if err != nil {
			return record{}, refuse(InvalidRecord, "Wrong %s: %v.", f.label, err)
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

// find returns the index of a record that can be edited.
func (z *Zone) find(id string) (int, error) {
	i := slices.IndexFunc(z.records, func(rec record) bool { return rec.ID == id && rec.Type != "SOA" })
	if i < 0 {
		return 0, refuse(RecordNotFound, "There is no such record. If there was one, it has changed in the meantime.")
	}
	if z.records[i].ReadOnly {
		return 0, errRecordReadOnly(z.records[i].Type)
	}
	return i, nil
}

func errRecordReadOnly(rrtype string) *Error {
	return refuse(RecordReadOnly, "bindhole cannot edit this %s record. Change it by hand.", rrtype)
}

// shareTTL tells whether BIND serves both records with the same TTL.
func (rec record) shareTTL(other record) bool {
	return strings.EqualFold(rec.name, other.name) && rec.Type == other.Type
}

// spreadTTL gives the TTL of a record to all that share it.
func (z *Zone) spreadTTL(ed *edit, rec record) {
	for i, old := range z.records {
		if rec.shareTTL(old) && rec.ttl != old.ttl {
			ed.records[i].TTL, ed.records[i].ttl = rec.TTL, rec.ttl
			ed.entries[old.entry].words = z.rewrite(old, ed.records[i])
		}
	}
}

// passOwner gives the name of a record to the next one if that has none of its
// own. It is for when the record goes away or gets another name.
func (z *Zone) passOwner(ed *edit, i int) {
	if i+1 < len(z.records) && z.inheritsOwner(i+1) {
		next := z.records[i+1]
		ed.open(next.entry)[0].put(relative(z.records[i].name, next.origin))
	}
}

func (z *Zone) inheritsOwner(i int) bool {
	return z.entries[z.records[i].entry].words[0].text == ""
}

// placeFor returns the index of the record that a new one goes after. The best
// one is the last with the same name and type, then the last with the same
// name, and then the last where $ORIGIN fits best.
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

// newEntry writes a record in the layout of the one that it goes after.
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

// rewrite returns the words of a record after a change. Those that stay the
// same keep their spelling.
func (z *Zone) rewrite(old, rec record) []word {
	words := slices.Clone(z.entries[old.entry].words)

	// This goes from the back to the front, as it can change the number of words.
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

// rewriteData puts the new data of a record into its words. With another number
// of words, or if a value was in more than one, the record goes on one line.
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

// write returns the data as words of a zone file.
func (rec *record) write(origin string) []string {
	var words []string
	for i, f := range fieldsOf(rec.Type, len(rec.Data)) {
		words = append(words, f.kind.write(rec.Data[i], origin))
	}
	return words
}

// put replaces the text of a word. If it stands in a column made with spaces,
// what follows stays in place.
func (w *word) put(text string) {
	rest := strings.TrimLeft(w.gap, " ")
	if spaces := len(w.gap) - len(rest); spaces > 1 && !strings.HasPrefix(rest, "\t") {
		w.gap = strings.Repeat(" ", max(1, len(w.text)+spaces-len(text))) + rest
	}
	w.text = text
}

// blanks returns a gap if there is nothing else in it, or else a space.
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
		words[i-1].gap += gap // a comment or a parenthesis
	}
	return slices.Delete(words, i, i+1)
}

// flatten puts a record on one line. It removes the parentheses and the line
// ends between the words, and moves the comments from there behind the record.
func flatten(words []word) {
	last := len(words) - 1
	var comments strings.Builder
	for i := range last {
		comments.WriteString(commentsIn(words[i].gap))
		words[i].gap = blanks(words[i].gap)
	}
	words[last].gap = comments.String() + withoutParentheses(words[last].gap)
}

// commentsIn returns the comments of a gap, each with a blank in front.
func commentsIn(gap string) string {
	var comments strings.Builder
	for line := range strings.Lines(gap) {
		if _, comment, ok := strings.Cut(line, ";"); ok {
			comments.WriteString(" ;" + strings.TrimRight(comment, "\r\n"))
		}
	}
	return comments.String()
}

// withoutParentheses removes the parentheses of a gap that are not in a comment.
func withoutParentheses(gap string) string {
	var end []byte // and not runes, as comments may not be UTF-8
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
