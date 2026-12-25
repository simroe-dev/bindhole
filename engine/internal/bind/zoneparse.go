package bind

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bindhole/engine/internal/refusal"
)

// Zone keeps the whole text of a zone file, so an edit changes only what it is
// about. The parser must never read a file differently than BIND, or edits hit
// the wrong text: it rejects what it is not sure about.
type Zone struct {
	name       string // in full, with the dot at the end
	entries    []entry
	records    []record // in the order of the file
	defaultTTL uint32
	hasTTL     bool // there is a $TTL
	lineEnd    string
	draft      bool // edits do not read the text again, see settle
	unchanged  bool // Update left the file as it was
}

// entry is what BIND takes for one line: a record or a directive, which
// parentheses can spread over several lines, a comment, or a blank line. The
// first word has no text if the entry starts with a blank or a comment.
type entry struct {
	line  int // where it starts
	words []word
}

func (e entry) isRecord() bool {
	if first := e.words[0].text; first != "" {
		return !strings.HasPrefix(first, "$")
	}
	return len(e.words) > 1
}

// word is a word as written, and the gap to the next: blanks, comments,
// parentheses and line ends.
type word struct{ text, gap string }

// record is a Record together with its place in the file.
type record struct {
	Record
	name    string // in full
	ttl     uint32 // in effect, even if the record has none of its own
	entry   int    // index in Zone.entries
	origin  string // in effect here
	ttlAt   int    // index of the TTL in the words of the entry, or 0
	classAt int    // the same for the class
	typeAt  int
	// What the record would get without a TTL of its own, or -1 if that is an
	// error, and what a record after this one would get.
	ttlBefore int64
	ttlAfter  uint32
	key       int // tells records apart during a batch, across its edits
}

func unsupported(line int, format string, args ...any) error {
	return refusal.New(refusal.ZoneUnsupported, "line %d: %s", line, fmt.Sprintf(format, args...))
}

// scanner cuts a zone file into words and gaps.
type scanner struct {
	text  string
	pos   int
	line  int
	depth int // of parentheses
}

// split loses nothing: joined, the entries give the text again.
func split(text string) ([]entry, error) {
	if i := strings.IndexByte(text, 0); i >= 0 {
		return nil, unsupported(1+strings.Count(text[:i], "\n"), "this is not a text file")
	}
	var entries []entry
	s := scanner{text: text, line: 1}
	for s.pos < len(text) {
		e := entry{line: s.line}
		for end := false; !end; {
			start := s.pos
			err := s.word() // only the first one of an entry can be empty
			if err != nil {
				return nil, err
			}
			middle := s.pos
			if end, err = s.gap(); err != nil {
				return nil, err
			}
			e.words = append(e.words, word{text[start:middle], text[middle:s.pos]})
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func (s *scanner) word() error {
	quoted := s.text[s.pos] == '"'
	if quoted {
		s.pos++
	}
	for ; s.pos < len(s.text); s.pos++ {
		switch c := s.text[s.pos]; {
		case c == '\\':
			s.pos++
			if s.pos == len(s.text) || s.text[s.pos] == '\n' || s.text[s.pos] == '\r' {
				return unsupported(s.line, "a backslash at the end of the line")
			}
		case quoted && c == '"':
			s.pos++
			return nil
		case quoted && c == '\n':
			return unsupported(s.line, "a quote without its counterpart")
		case !quoted && strings.IndexByte(" \t\r\n;()\"", c) >= 0:
			return nil
		}
	}
	if quoted {
		return unsupported(s.line, "a quote without its counterpart")
	}
	return nil
}

// gap moves to the next word, and returns true if the entry ends first.
func (s *scanner) gap() (end bool, err error) {
	for ; s.pos < len(s.text); s.pos++ {
		switch s.text[s.pos] {
		case ' ', '\t':
		case '(':
			s.depth++
		case ')':
			if s.depth--; s.depth < 0 {
				return false, unsupported(s.line, "a parenthesis without its counterpart")
			}
		case ';':
			for s.pos+1 < len(s.text) && s.text[s.pos+1] != '\n' {
				s.pos++
			}
		case '\r': // for BIND, it ends a line even without \n
			if !strings.HasPrefix(s.text[s.pos:], "\r\n") {
				return false, unsupported(s.line, "a carriage return in the middle of the line")
			}
		case '\n':
			s.line++
			if s.depth == 0 {
				s.pos++
				return true, nil
			}
		default:
			return false, nil
		}
	}
	if s.depth > 0 {
		return false, unsupported(s.line, "a parenthesis without its counterpart")
	}
	return true, nil
}

func join(entries []entry) string {
	var b strings.Builder
	for _, e := range entries {
		for _, w := range e.words {
			b.WriteString(w.text)
			b.WriteString(w.gap)
		}
	}
	return b.String()
}

var (
	classIN  = regexp.MustCompile(`^(?i:IN|CLASS1)$`)
	typeForm = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
)

// parser keeps what one entry hands on to the next.
type parser struct {
	origin     string
	owner      string // of the last record, empty before the first one
	lastTTL    int64  // the last one that a record had for itself, or -1
	defaultTTL int64  // what $TTL says, or -1
	firstTTL   int64  // what the first $TTL says, or -1
	// Without $TTL, a record without a TTL gets the last one. But BIND changes
	// that one too when it gives records with the same name and type one TTL.
	// If they differ, mixed is set: bindhole cannot know what the last one is.
	ttls  map[string]uint32 // by name and type
	mixed bool
}

// parseZone wants the name with the dot at the end.
func parseZone(name, text string) (*Zone, error) {
	entries, err := split(text)
	if err != nil {
		return nil, err
	}
	z := &Zone{name: name, entries: entries, lineEnd: "\n"}
	if strings.Contains(text, "\r\n") {
		z.lineEnd = "\r\n"
	}
	p := parser{origin: name, lastTTL: -1, defaultTTL: -1, firstTTL: -1, ttls: map[string]uint32{}}
	var soa *record
	for i, e := range entries {
		first := e.words[0]
		switch {
		case first.text == "" && strings.HasPrefix(first.gap, "("):
			return nil, unsupported(e.line, "a parenthesis at the start of the line")
		case first.text == "" && len(e.words) == 1:
			continue // a comment or a blank line
		case strings.HasPrefix(first.text, "$"):
			if err := p.directive(e); err != nil {
				return nil, err
			}
			continue
		}
		rec, err := p.record(e)
		if err != nil {
			return nil, err
		}
		rec.entry = i
		rec.Name = relative(rec.name, name)
		if rec.Type == "SOA" {
			if soa != nil {
				return nil, unsupported(e.line, "a second SOA record")
			}
			if rec.Name != "@" {
				return nil, unsupported(e.line, "the SOA record is for %s, but the zone is %s", rec.name, name)
			}
			soa = &rec
		}
		z.records = append(z.records, rec)
	}
	if soa == nil {
		return nil, refusal.New(refusal.ZoneUnsupported, "there is no SOA record")
	}
	z.defaultTTL = soa.ttl
	if p.firstTTL >= 0 {
		z.hasTTL = true
		z.defaultTTL = uint32(p.firstTTL)
	}
	z.identify()
	return z, nil
}

func (p *parser) directive(e entry) error {
	name := strings.ToUpper(e.words[0].text)
	if name != "$ORIGIN" && name != "$TTL" {
		return unsupported(e.line, "%s is not supported", name)
	}
	if len(e.words) != 2 || e.words[1].text[0] == '"' {
		return unsupported(e.line, "%s needs exactly one value", name)
	}
	value := e.words[1].text
	if name == "$ORIGIN" {
		origin, err := fullName(value, p.origin)
		if err != nil {
			return unsupported(e.line, "%v", err)
		}
		p.origin = origin
		return nil
	}
	ttl, err := parseTTL(value)
	if err != nil {
		return unsupported(e.line, "%v", err)
	}
	p.defaultTTL = int64(ttl)
	if p.firstTTL < 0 {
		p.firstTTL = p.defaultTTL
	}
	return nil
}

func (p *parser) record(e entry) (record, error) {
	rec := record{origin: p.origin}
	if err := p.readOwner(&rec, e.words[0].text); err != nil {
		return record{}, unsupported(e.line, "%v", err)
	}
	own, err := rec.readFields(e.words)
	if err != nil {
		return record{}, unsupported(e.line, "%v", err)
	}
	if err := p.setTTL(&rec, own); err != nil {
		return record{}, unsupported(e.line, "%v", err)
	}
	p.noteTTL(&rec)
	return rec, nil
}

// readOwner gives an entry without a name that of the record before.
func (p *parser) readOwner(rec *record, owner string) error {
	if owner != "" {
		if owner[0] == '"' {
			return errors.New("a name in quotes")
		}
		name, err := fullName(owner, p.origin)
		if err != nil {
			return err
		}
		p.owner = name
	}
	if p.owner == "" {
		return errors.New("the first record has no name")
	}
	rec.name = p.owner
	return nil
}

// readFields returns the record's own TTL, or -1.
func (rec *record) readFields(words []word) (int64, error) {
	// The TTL can stand before or after the class, and both can be missing.
	at := 1
	if at < len(words) && classIN.MatchString(words[at].text) {
		rec.classAt = at
		at++
	}
	own := int64(-1)
	if at < len(words) && words[at].text[0] >= '0' && words[at].text[0] <= '9' {
		ttl, err := parseTTL(words[at].text)
		if err != nil {
			return 0, err
		}
		own = int64(ttl)
		rec.ttlAt = at
		at++
	}
	if rec.classAt == 0 && at < len(words) && classIN.MatchString(words[at].text) {
		rec.classAt = at
		at++
	}
	if at == len(words) || !typeForm.MatchString(words[at].text) {
		return 0, errors.New("a record without a type")
	}
	rec.typeAt = at
	rec.Type = strings.ToUpper(words[at].text)
	if !rec.readData(words[at+1:]) {
		rec.ReadOnly = true
		rec.Data = rawData(words[at+1:])
		if rec.Type == "SOA" {
			return 0, errors.New("cannot read the SOA record")
		}
	}
	return own, nil
}

func (p *parser) setTTL(rec *record, own int64) error {
	rec.ttlBefore = p.lastTTL
	if p.defaultTTL >= 0 {
		rec.ttlBefore = p.defaultTTL
	}
	switch {
	case own >= 0:
		p.lastTTL = own
		rec.ttl = uint32(own)
	case rec.ttlBefore >= 0 && (p.defaultTTL >= 0 || !p.mixed):
		rec.ttl = uint32(rec.ttlBefore)
	case rec.Type == "SOA" && rec.ttlBefore < 0: // then its last field becomes the default
		ttl, err := parseTTL(rec.Data[6])
		if err != nil {
			return err
		}
		rec.ttl = ttl
		p.defaultTTL = int64(ttl)
	default:
		return errors.New("a record without a TTL, and no $TTL before it")
	}
	return nil
}

func (p *parser) noteTTL(rec *record) {
	rec.ttlAfter = rec.ttl
	if p.defaultTTL >= 0 {
		rec.ttlAfter = uint32(p.defaultTTL)
		return
	}
	key := strings.ToLower(rec.name) + " " + rec.Type
	if first, ok := p.ttls[key]; !ok {
		p.ttls[key] = rec.ttl
	} else if first != rec.ttl {
		p.mixed = true
	}
}

func parseTTL(word string) (uint32, error) {
	ttl, err := parseSeconds(word)
	if err == nil && ttl > maxTTL {
		err = fmt.Errorf("the TTL %s is too large", word)
	}
	return ttl, err
}

// readData fails for data that bindhole cannot write, which makes the record
// read-only.
func (rec *record) readData(words []word) bool {
	// For every type, BIND reads data that start with \# as bytes in hex (RFC 3597).
	if len(words) > 0 && words[0].text == `\#` {
		return false
	}
	texts := dataWords(rec.Type, words)
	list := fieldsOf(rec.Type, len(texts))
	for i, f := range list {
		value, err := f.kind.read(texts[i], rec.origin)
		if err != nil {
			return false
		}
		rec.Data = append(rec.Data, value)
	}
	return list != nil
}

// dataWords returns one word for each value of a record.
func dataWords(rrtype string, words []word) []string {
	list := fields[rrtype]
	last := len(list) - 1
	if last >= 0 && list[last].kind == param {
		return rawData(words) // BIND takes key="value" for one word
	}
	texts := make([]string, len(words))
	for i, w := range words {
		texts[i] = w.text
	}
	// BIND allows a long hex number in pieces.
	if last >= 0 && list[last].kind == hexadecimal && len(texts) > last {
		texts = append(texts[:last], strings.Join(texts[last:], ""))
	}
	return texts
}

// rawData glues words without a gap: BIND takes key="value" for one word, the
// scanner for two.
func rawData(words []word) []string {
	data := []string{}
	glue := false
	for _, w := range words {
		if glue {
			data[len(data)-1] += w.text
		} else {
			data = append(data, w.text)
		}
		glue = w.gap == ""
	}
	return data
}

// identify fills in what clients see: the ID, and a TTL other than the default.
func (z *Zone) identify() {
	seen := map[string]int{}
	for i := range z.records {
		rec := &z.records[i]
		if rec.ttlAt > 0 || rec.ttl != z.defaultTTL {
			rec.TTL = new(rec.ttl)
		}
		sum := sha256.Sum256([]byte(rec.content() + strconv.FormatUint(uint64(rec.ttl), 10)))
		id := fmt.Sprintf("%x", sum[:8])
		rec.ID = fmt.Sprintf("%s-%d", id, seen[id])
		seen[id]++
	}
}

// content is equal for records that say the same, whatever their TTL.
func (rec *record) content() string {
	data := slices.Clone(rec.Data)
	if !rec.ReadOnly {
		list := fieldsOf(rec.Type, len(data))
		for i, f := range list {
			if f.kind == host || f.kind == mailbox {
				data[i] = strings.ToLower(data[i])
			}
		}
		// The order of the parameters means nothing.
		if i := slices.IndexFunc(list, func(f field) bool { return f.kind == param }); i >= 0 {
			slices.Sort(data[i:])
		}
	}
	return fmt.Sprintf("%q %s %q", strings.ToLower(rec.name), rec.Type, data)
}

// Name returns the name of the zone without the dot at the end.
func (z *Zone) Name() string { return strings.TrimSuffix(z.name, ".") }

// Summary is what a list of zones, or the page of one, shows of a zone without its records.
type Summary struct {
	Name       string // without the dot at the end
	SOA        SOA
	DefaultTTL uint32
	Records    int // all but the SOA record
}

// Summary returns what a list shows of the zone.
func (z *Zone) Summary() Summary {
	return Summary{z.Name(), z.SOA(), z.DefaultTTL(), len(z.records) - 1}
}

// DefaultTTL returns the TTL of records that have none of their own.
func (z *Zone) DefaultTTL() uint32 { return z.defaultTTL }

// Records returns the records with name and rrtype, where "" means any, but
// never the SOA.
func (z *Zone) Records(name, rrtype string) []Record {
	list := []Record{}
	for _, rec := range z.records {
		if rec.Type != "SOA" &&
			(name == "" || strings.EqualFold(rec.Name, relative(name, z.name))) &&
			(rrtype == "" || strings.EqualFold(rec.Type, rrtype)) {
			list = append(list, rec.Record)
		}
	}
	return list
}

// SOA is the data of the SOA record of a zone.
type SOA struct {
	MName   string `json:"mname"` // the primary name server
	RName   string `json:"rname"` // the mail address of the admin, with a dot for the @
	Serial  uint32 `json:"serial"`
	Refresh uint32 `json:"refresh"`
	Retry   uint32 `json:"retry"`
	Expire  uint32 `json:"expire"`
	Minimum uint32 `json:"minimum"` // how long others remember that a name does not exist
}

// SOA returns the data of the SOA record.
func (z *Zone) SOA() SOA {
	d := z.records[z.soa()].Data
	n := func(i int) uint32 {
		v, _ := strconv.ParseUint(d[i], 10, 32) // the parser has checked it
		return uint32(v)
	}
	return SOA{d[0], d[1], n(2), n(3), n(4), n(5), n(6)}
}

func (z *Zone) soa() int {
	return slices.IndexFunc(z.records, func(rec record) bool { return rec.Type == "SOA" })
}
