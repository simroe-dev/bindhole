package bind

import (
	"strconv"
	"strings"
)

// bulkWork is how many changed sets times records make SetRecords replace the lines of
// those sets in one step. One change after the other reads the whole zone each time, which
// takes minutes for tens of thousands of them.
const bulkWork = 5_000_000

// replaceSets gives the zone the records of want for the sets in changed, in one step: their
// old lines go, and the new ones come at the end of the file. It returns errUnsure if the
// text does not give exactly these records.
func (z *Zone) replaceSets(changed map[nameType]bool, want map[nameType][]Record) error {
	added, err := z.checkSets(changed, want)
	if err != nil {
		return err
	}
	ed, err := z.without(changed)
	if err != nil {
		return err
	}
	z.appendAtEnd(ed, added)
	if z.finish(ed) != nil {
		return errUnsure
	}
	return nil
}

// checkSets checks the new records of the changed sets, and returns them by name and type.
func (z *Zone) checkSets(
	changed map[nameType]bool, want map[nameType][]Record,
) ([]record, error) {
	var list []record
	for _, key := range sortedKeys(want) {
		if !changed[key] {
			continue
		}
		set := make([]record, len(want[key]))
		for i, r := range want[key] {
			rec, err := z.check(r, record{})
			if err != nil {
				return nil, err
			}
			set[i] = rec
		}
		if err := checkSet(set); err != nil {
			return nil, err
		}
		list = append(list, set...)
	}
	return list, nil
}

// without returns an edit of the zone without the lines of the records of the sets in gone.
// The other records keep their names and TTLs. A file without $TTL gets one, so that no
// record takes its TTL from the line before any more.
func (z *Zone) without(gone map[nameType]bool) (*edit, error) {
	ed := z.begin()
	ed.records = ed.records[:0]
	dropped := make([]bool, len(z.entries))
	after := false // the record before goes
	for i, rec := range z.records {
		if rec.Type != "SOA" && gone[setKey(rec.Record)] {
			if rec.ReadOnly {
				return nil, errRecordReadOnly(rec.Type)
			}
			dropped[rec.entry], after = true, true
			continue
		}
		if after {
			z.stateName(ed, i)
		}
		if !z.hasTTL && rec.ttlAt == 0 && rec.ttl != z.defaultTTL {
			ed.entries[rec.entry].words = insertTTL(ed.open(rec.entry), rec.ttl)
		}
		after = false
		ed.records = append(ed.records, rec)
	}
	entries := ed.entries[:0]
	for i, e := range ed.entries {
		if !dropped[i] {
			entries = append(entries, e)
		}
	}
	ed.entries = entries
	if !z.hasTTL {
		z.setDefaultTTL(ed, z.defaultTTL)
	}
	return ed, nil
}

// stateName writes the name of record i into its line, if it took it from the line before.
func (z *Zone) stateName(ed *edit, i int) {
	rec := z.records[i]
	if words := ed.open(rec.entry); words[0].text == "" {
		words[0].put(relative(rec.name, rec.origin))
	}
}

// appendAtEnd adds records behind the last line, with their names written for the zone.
func (z *Zone) appendAtEnd(ed *edit, records []record) {
	if len(records) == 0 {
		return
	}
	last := ed.open(len(ed.entries) - 1)
	if w := &last[len(last)-1]; !strings.HasSuffix(w.gap, "\n") {
		w.gap += z.lineEnd // the file's last line had no newline
	}
	ed.entries = append(ed.entries, z.restored(ed.entries)...)
	// The new lines are laid out like the SOA record, each with its name.
	model := z.records[z.soa()]
	model.name, model.origin, model.ttlAfter = "", z.name, z.defaultTTL
	for _, rec := range records {
		ed.entries = append(ed.entries, z.newEntry(model, rec))
		ed.records = append(ed.records, rec)
	}
}

// restored returns the directives that set $ORIGIN and $TTL, as they are at the end of
// entries, back to those of the zone.
func (z *Zone) restored(entries []entry) []entry {
	origin, ttl := z.name, z.defaultTTL
	for _, e := range entries {
		// The parser has read these values, so they cannot fail here.
		switch strings.ToUpper(e.words[0].text) {
		case "$ORIGIN":
			origin, _ = fullName(e.words[1].text, origin)
		case "$TTL":
			ttl, _ = parseTTL(e.words[1].text)
		}
	}
	var list []entry
	if !strings.EqualFold(origin, z.name) {
		list = append(list, z.directive("$ORIGIN", z.name))
	}
	if ttl != z.defaultTTL {
		list = append(list, z.directive("$TTL", strconv.FormatUint(uint64(z.defaultTTL), 10)))
	}
	return list
}

// directive is a line like "$TTL 3600".
func (z *Zone) directive(name, value string) entry {
	return entry{words: []word{{name, " "}, {value, z.lineEnd}}}
}
