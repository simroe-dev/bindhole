package bind

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Options is what the options statement of named.conf says about the options
// that bindhole can edit.
type Options struct {
	File string `json:"file"` // where the statement is
	// Values has a Listen, a []string, a bool, a string or a RateLimit for each
	// option, or nil if it is not set.
	Values   map[string]any    `json:"options"`
	ReadOnly map[string]string `json:"read_only"` // what bindhole cannot edit, as it is in the file
	Warnings []string          `json:"warnings"`
	// ClosedByDefault has the options for which unset means closed, not BIND's
	// default.
	ClosedByDefault []string `json:"closed_by_default"`

	openBy string // the option that lets everyone use recursion, or ""
}

// Listen is the value of listen-on and listen-on-v6.
type Listen struct {
	Port      *uint16  `json:"port"` // nil for the usual one
	Addresses []string `json:"addresses"`
}

// RateLimit is what bindhole edits of the rate-limit statement.
type RateLimit struct {
	ResponsesPerSecond uint16 `json:"responses_per_second"` // same answers to one network
	LogOnly            bool   `json:"log_only"`             // log what it would drop
}

type option struct {
	name string
	kind optionKind
	bits int // how long an address has to be, or 0 for any
}

type optionKind int

const (
	listenKind  optionKind = iota // a Listen
	addressKind                   // a list of strings
	boolKind
	textKind
	rateKind // a RateLimit
)

// knownOptions are those that bindhole can edit.
var knownOptions = []option{
	{"listen-on", listenKind, 32},
	{"listen-on-v6", listenKind, 128},
	{"allow-query", addressKind, 0},
	{"allow-transfer", addressKind, 0},
	{"recursion", boolKind, 0},
	{"version", textKind, 0},
	{"hostname", textKind, 0},
	{"server-id", textKind, 0},
	{"querylog", boolKind, 0},
	{"rate-limit", rateKind, 0},
	{allowRecursion, addressKind, 0}, // the last one, as closedValue goes by the others
}

// Options returns the options as they are in the file. named may still work with
// other ones, as it only reads the file when someone tells it to.
func (c *NamedConf) Options(ctx context.Context) (*Options, error) {
	root, err := loadConf(c.Path)
	if err != nil {
		return nil, err
	}
	f, block, err := root.options()
	if err != nil {
		return nil, err
	}
	o := f.readOptions(block)
	o.ClosedByDefault = slices.AppendSeq([]string{}, maps.Keys(c.closed()))
	slices.Sort(o.ClosedByDefault)
	lines, err := c.Checkconf.Check(ctx, sameNames, c.Path)
	if err != nil {
		lines = []string{err.Error()}
	}
	o.Warnings = append(o.Warnings, lines...)
	return o, nil
}

// SetOptions changes the options in values, removes those that are null, and
// describes each change. A null for an option that is closed by default closes
// it.
func (c *NamedConf) SetOptions(ctx context.Context, values map[string]json.RawMessage) ([]string, error) {
	unlock, err := c.StateDir.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	root, err := loadConf(c.Path)
	if err != nil {
		return nil, err
	}
	return c.writeOptions(ctx, root, values)
}

// writeOptions changes the options in the loaded configuration, while the lock
// is held.
func (c *NamedConf) writeOptions(
	ctx context.Context, root *confFile, values map[string]json.RawMessage,
) ([]string, error) {
	f, block, err := root.options()
	if err != nil {
		return nil, err
	}
	next, changes, err := f.changeOptions(block, values, c.closed())
	if err != nil || changes == nil {
		return nil, err
	}
	ch, err := c.prepare(ctx, root, f.file, next)
	if err != nil {
		return nil, err
	}
	defer ch.discard()
	return changes, ch.commit()
}

func (c *confFile) options() (*confFile, part, error) {
	for _, f := range c.all() {
		if block, ok := optionsBlock(f.statements); ok {
			return f, block, nil
		}
	}
	return nil, part{}, c.missing(fmt.Sprintf("There is no options statement in %s.", c.path))
}

func optionsBlock(list []statement) (part, bool) {
	for _, st := range list {
		if isOptions(st) && len(st.parts) == 2 && st.parts[1].block != nil {
			return st.parts[1], true
		}
	}
	return part{}, false
}

func isOptions(st statement) bool { return st.keyword() == "options" }

// readOptions makes an option read-only if it is set twice, in an unknown form,
// in an included file, or maybe in an include that bindhole cannot follow.
func (c *confFile) readOptions(block part) *Options {
	o := &Options{File: c.path, Values: map[string]any{}, ReadOnly: map[string]string{}, Warnings: []string{}}
	included, missed := c.inside(block)
	list := slices.Concat(block.block, included)
	var unseen []string // the includes that bindhole cannot follow, as they are written
	for _, m := range missed {
		o.Warnings = append(o.Warnings, m.err.Error())
		unseen = append(unseen, "include "+m.path.text+";")
	}
	if o.openBy = openBy(list); o.openBy != "" {
		o.Warnings = append(o.Warnings, openWarning)
	}
	for _, opt := range knownOptions {
		var value any
		var found []string
		editable := true
		for i, st := range list {
			if st.keyword() != opt.name {
				continue
			}
			var ok bool
			value, ok = opt.read(st)
			editable = editable && ok && found == nil && i < len(block.block)
			found = append(found, st.String()+";")
		}
		// An unseen include may set the option, or add another listen-on.
		if unseen != nil && (found == nil || opt.kind == listenKind) {
			editable = false
			found = append(found, unseen...)
		}
		if editable {
			o.Values[opt.name] = value
		} else {
			o.ReadOnly[opt.name] = strings.Join(found, " ")
		}
	}
	return o
}

// inside returns what the files say that a block includes, and the includes that bindhole
// cannot follow.
func (c *confFile) inside(block part) (list []statement, missed []include) {
	for _, inc := range c.includes {
		if inc.path.start < block.start || inc.path.start > block.end {
			continue
		}
		statements, more := inc.contents()
		list = slices.Concat(list, statements)
		missed = append(missed, more...)
	}
	return list, missed
}

// optionEdit is a change of the options in the making.
type optionEdit struct {
	have     *Options
	included []statement
	closed   map[string]any // stand in for null; nil to keep BIND's defaults
	text     string         // the file with the changes so far
	want     map[string]any // the new values
	changes  []string       // for the log
}

// changeOptions returns the text with the new values. closed has the values that
// stand in for null, or is nil to keep BIND's defaults.
func (c *confFile) changeOptions(
	block part, values map[string]json.RawMessage, closed map[string]any,
) (next string, changes []string, err error) {
	if err := checkNames(values); err != nil {
		return "", nil, err
	}
	included, _ := c.inside(block) // readOptions tells what is missing
	e := &optionEdit{have: c.readOptions(block), included: included, closed: closed,
		text: c.text, want: map[string]any{}}
	for _, opt := range knownOptions {
		raw, ok := values[opt.name]
		if !ok && opt.name == allowRecursion && e.have.isUnset(opt.name) {
			raw, ok = json.RawMessage("null"), true // unset is only safe with some values of the others
		}
		if !ok {
			continue
		}
		if err := e.change(opt, raw); err != nil {
			return "", nil, err
		}
	}

	// Verify the result of all this cutting and pasting.
	if !c.differsIn(e.text, e.want) {
		return "", nil, refuse(ConfigUnsupported, "The way %s is written, bindhole cannot make this change. Make it by hand.", c.path)
	}
	return e.text, e.changes, nil
}

func checkNames(values map[string]json.RawMessage) error {
	var names []string
	for _, opt := range knownOptions {
		names = append(names, opt.name)
	}
	for name := range values {
		if !slices.Contains(names, name) {
			return refuse(InvalidOption, "bindhole cannot edit the option %q, only %s.", name, strings.Join(names, ", "))
		}
	}
	return nil
}

func (o *Options) isUnset(name string) bool {
	value, editable := o.Values[name]
	return editable && value == nil
}

func (e *optionEdit) change(opt option, raw json.RawMessage) error {
	if found, ok := e.have.ReadOnly[opt.name]; ok {
		return refuse(OptionReadOnly, "bindhole cannot edit this, change it by hand: %s", found)
	}
	old := e.have.Values[opt.name]
	value, err := opt.parse(raw, old)
	if err != nil {
		return refuse(InvalidOption, "Wrong %s: %v.", opt.name, err)
	}
	if value == nil {
		value = e.closedValue(opt.name)
	}
	if reflect.DeepEqual(value, old) {
		return nil
	}
	if e.text, err = opt.set(e.text, value); err != nil {
		return fmt.Errorf("cannot change %s: %w", opt.name, err)
	}
	e.want[opt.name] = value
	if value == nil {
		e.changes = append(e.changes, opt.name+" removed")
	} else {
		e.changes = append(e.changes, opt.name+" "+opt.write(value))
	}
	return nil
}

// closedValue is what an option gets in place of null, or nil to remove it.
func (e *optionEdit) closedValue(name string) any {
	if e.closed == nil {
		return nil
	}
	if name != allowRecursion {
		return e.closed[name]
	}
	list, err := parseConf(e.text)
	if err != nil {
		return nil // changeOptions refuses this text
	}
	block, _ := optionsBlock(list)
	options := slices.DeleteFunc(slices.Concat(block.block, e.included),
		func(st statement) bool { return st.keyword() == allowRecursion })
	if openBy(options) == "allow-query" {
		return ownNetworks
	}
	return nil
}

// differsIn reports whether text is the file with these option values, and
// nothing else changed.
func (c *confFile) differsIn(text string, values map[string]any) bool {
	list, err := parseConf(text)
	if err != nil {
		return false
	}
	before, _ := optionsBlock(c.statements)
	after, ok := optionsBlock(list)
	changed := func(st statement) bool { _, ok := values[st.keyword()]; return ok }
	if !ok || !sameExcept(c.statements, list, isOptions) ||
		!sameExcept(before.block, after.block, changed) || !keptInRate(values, before, after) {
		return false
	}
	got := (&confFile{statements: list}).readOptions(after)
	for name, value := range values {
		if v, ok := got.Values[name]; !ok || !reflect.DeepEqual(v, value) {
			return false
		}
	}
	return true
}

// read fails for a form that bindhole does not know.
func (opt option) read(st statement) (value any, ok bool) {
	if !utf8.ValidString(st.String()) { // JSON could not show it
		return nil, false
	}
	if opt.kind == rateKind {
		return readRate(st)
	}
	parts := st.parts[1:]
	var port *uint16
	if opt.kind == listenKind && len(parts) == 3 && strings.EqualFold(parts[0].text, "port") {
		n, err := strconv.ParseUint(parts[1].text, 10, 16)
		if err != nil || strings.HasPrefix(parts[1].text, "0") { // BIND reads 010 as 8
			return nil, false
		}
		port = new(uint16(n))
		parts = parts[2:]
	}
	if len(parts) != 1 {
		return nil, false
	}
	p := parts[0]
	switch opt.kind {
	case boolKind:
		v, ok := parseBool(p.text)
		return v, ok
	case textKind:
		return opt.readText(p)
	}
	list := []string{}
	for _, element := range p.block {
		list = append(list, element.String())
	}
	if opt.kind == listenKind {
		return Listen{port, list}, p.block != nil
	}
	return list, p.block != nil
}

// keyword finds the word that a textKind option takes without quotes, such as
// none, which makes named answer nothing.
func (opt option) keyword(s string) (string, bool) {
	words := []string{"none"}
	if opt.name == "server-id" {
		words = append(words, "hostname") // the name of the server
	}
	i := slices.IndexFunc(words, func(w string) bool { return strings.EqualFold(w, s) })
	if i < 0 {
		return "", false
	}
	return words[i], true
}

// readText fails for a word without quotes that is no keyword.
func (opt option) readText(p part) (string, bool) {
	if word, ok := opt.keyword(p.text); ok {
		return word, true
	}
	text := p.value()
	if _, ok := opt.keyword(text); ok { // a quoted keyword is a text: the quotes tell it apart
		return p.text, true
	}
	return text, strings.HasPrefix(p.text, `"`)
}

// parse accepts whatever old has, as BIND accepted it, however unusual.
func (opt option) parse(raw json.RawMessage, old any) (any, error) {
	if string(raw) == "null" {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	switch opt.kind {
	case listenKind:
		var v Listen
		if dec.Decode(&v) != nil {
			return nil, errors.New(`it must look like {"port": 53, "addresses": ["any"]}, or be null`)
		}
		if v.Port != nil && *v.Port == 0 {
			return nil, errors.New("0 is not a port")
		}
		before, _ := old.(Listen)
		return v, opt.checkList(v.Addresses, before.Addresses)
	case addressKind:
		var v []string
		if dec.Decode(&v) != nil {
			return nil, errors.New(`it must be a list like ["localhost", "192.0.2.0/24"], or null`)
		}
		before, _ := old.([]string)
		return v, opt.checkList(v, before)
	case boolKind:
		var v bool
		if dec.Decode(&v) != nil {
			return nil, errors.New("it must be true, false or null")
		}
		return v, nil
	case rateKind:
		var v RateLimit
		if dec.Decode(&v) != nil {
			return nil, errors.New(`it must look like {"responses_per_second": 10}, or be null`)
		}
		if n := v.ResponsesPerSecond; v != old && (n < 1 || n > 1000) {
			return nil, errors.New("responses_per_second must be from 1 to 1000")
		}
		return v, nil
	default:
		var v string
		if dec.Decode(&v) != nil {
			return nil, errors.New("it must be a text or null")
		}
		if word, ok := opt.keyword(v); ok {
			return word, nil
		}
		if v != old && (len(v) > 255 || strings.ContainsAny(v, `"\`) || strings.ContainsFunc(v, unicode.IsControl)) {
			return nil, errors.New(`it must not have more than 255 characters, quotes, backslashes, or control characters`)
		}
		return v, nil
	}
}

// checkList checks the elements that are new, and puts them in the usual form.
func (opt option) checkList(list, old []string) error {
	if len(list) == 0 && (list == nil || old == nil || len(old) > 0) {
		return errors.New(`the list is empty. If you mean no address at all, use ["none"]`)
	}
	for i, element := range list {
		if slices.Contains(old, element) {
			continue
		}
		checked, err := opt.checkAddress(element)
		if err != nil {
			return err
		}
		list[i] = checked
	}
	return nil
}

var aclName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// checkAddress takes an address, network or ACL name, maybe negated with !.
// named-checkconf checks that the ACL exists.
func (opt option) checkAddress(element string) (string, error) {
	rest := strings.TrimPrefix(element, "!")
	if aclName.MatchString(rest) {
		return element, nil
	}
	var addr netip.Addr
	checked := ""
	if network, err := netip.ParsePrefix(rest); err == nil {
		if network != network.Masked() {
			return "", fmt.Errorf("%s is no network, the address before the slash must be %s", rest, network.Masked().Addr())
		}
		addr, checked = network.Addr(), network.String()
	} else if addr, err = netip.ParseAddr(rest); err == nil && addr.Zone() == "" {
		checked = addr.String()
	} else {
		return "", fmt.Errorf("%q is not an address, a network like 192.0.2.0/24, or the name of an ACL", element)
	}
	// named-checkconf does not notice this.
	if opt.bits != 0 && opt.bits != addr.BitLen() {
		return "", fmt.Errorf("%s does not work here, listen-on is for IPv4 and listen-on-v6 for IPv6", rest)
	}
	return strings.TrimSuffix(element, rest) + checked, nil
}

func (opt option) write(value any) string {
	switch v := value.(type) {
	case RateLimit:
		list := []string{fmt.Sprintf("responses-per-second %d", v.ResponsesPerSecond)}
		if v.LogOnly {
			list = append(list, "log-only yes")
		}
		return writeList(list)
	case Listen:
		if v.Port != nil {
			return fmt.Sprintf("port %d %s", *v.Port, writeList(v.Addresses))
		}
		return writeList(v.Addresses)
	case []string:
		return writeList(v)
	case bool:
		if v {
			return "yes"
		}
		return "no"
	case string:
		if _, ok := opt.keyword(v); ok { // without quotes, it is not a text
			return v
		}
		return `"` + v + `"`
	}
	return ""
}

func writeList(list []string) string { return "{ " + strings.Join(list, "; ") + "; }" }

func (opt option) set(text string, value any) (string, error) {
	list, err := parseConf(text)
	if err != nil {
		return "", err
	}
	block, ok := optionsBlock(list)
	if !ok {
		return "", errors.New("the options statement is missing from the text")
	}
	i := slices.IndexFunc(block.block, func(st statement) bool { return st.keyword() == opt.name })
	if i < 0 {
		return appendTo(text, block, opt.name+" "+opt.write(value)), nil
	}
	st := block.block[i]
	last := st.parts[len(st.parts)-1]
	switch v := value.(type) {
	case nil:
		return removeStatement(text, st), nil
	case RateLimit:
		return setRate(text, v)
	case []string:
		return changeList(text, last, v), nil
	case Listen:
		text = changeList(text, last, v.Addresses)
		switch name, hasPort := st.parts[0], len(st.parts) > 2; {
		case hasPort && v.Port != nil:
			return replacePart(text, st.parts[2], strconv.Itoa(int(*v.Port))), nil
		case hasPort:
			return text[:st.parts[1].start] + text[last.start:], nil
		case v.Port != nil:
			return text[:name.end] + fmt.Sprintf(" port %d", *v.Port) + text[name.end:], nil
		}
		return text, nil
	}
	word := opt.write(value)
	if last.start == st.parts[0].end { // version"x"
		word = " " + word
	}
	if strings.HasPrefix(text[last.end:], "/*") { // version "x"/* y */
		word += " "
	}
	return replacePart(text, last, word), nil
}

func parseBool(text string) (value, ok bool) {
	switch strings.ToLower(text) {
	case "yes", "true", "1":
		return true, true
	case "no", "false", "0":
		return false, true
	}
	return false, false
}

func isRateLimit(st statement) bool { return st.keyword() == "rate-limit" }

// editsRate tells the statements in a rate-limit block that bindhole edits from
// those that it only keeps.
func editsRate(name string) bool { return name == "responses-per-second" || name == "log-only" }

// readRate fails if the block limits more than the responses, as bindhole would
// not show that.
func readRate(st statement) (value any, ok bool) {
	if len(st.parts) != 2 || st.parts[1].block == nil {
		return nil, false
	}
	var rate RateLimit
	seen := map[string]bool{}
	for _, inner := range st.parts[1].block {
		name := inner.keyword()
		if !editsRate(name) {
			if strings.HasSuffix(name, "-per-second") {
				return nil, false
			}
			continue
		}
		if seen[name] || len(inner.parts) != 2 || !rate.take(name, inner.parts[1].text) {
			return nil, false
		}
		seen[name] = true
	}
	return rate, true
}

// take reads the value of responses-per-second or log-only.
func (r *RateLimit) take(name, word string) (ok bool) {
	if name == "log-only" {
		r.LogOnly, ok = parseBool(word)
		return ok
	}
	n, err := strconv.ParseUint(word, 10, 16)
	r.ResponsesPerSecond = uint16(n)
	return err == nil && (word == "0" || !strings.HasPrefix(word, "0")) // BIND reads 010 as 8
}

// setRate changes the rate-limit statement that is in text, and keeps whatever
// else its block has.
func setRate(text string, want RateLimit) (string, error) {
	number := strconv.Itoa(int(want.ResponsesPerSecond))
	text, err := setInRate(text, "responses-per-second", number, true)
	if err != nil {
		return "", err
	}
	logOnly := "no"
	if want.LogOnly {
		logOnly = "yes"
	}
	return setInRate(text, "log-only", logOnly, want.LogOnly)
}

// setInRate parses text itself, as each edit moves what is behind it. A missing
// statement is only added if add is set.
func setInRate(text, name, word string, add bool) (string, error) {
	list, err := parseConf(text)
	if err != nil {
		return "", err
	}
	options, _ := optionsBlock(list)
	i := slices.IndexFunc(options.block, isRateLimit)
	if i < 0 || len(options.block[i].parts) != 2 {
		return "", errors.New("the rate-limit statement is missing from the text")
	}
	block := options.block[i].parts[1]
	named := func(st statement) bool { return st.keyword() == name }
	switch j := slices.IndexFunc(block.block, named); {
	case j >= 0:
		return replacePart(text, block.block[j].parts[1], word), nil
	case add:
		return appendTo(text, block, name+" "+word), nil
	}
	return text, nil
}

// keptInRate reports whether a change of rate-limit left the other statements of
// its block alone. Removing the whole statement takes them along.
func keptInRate(values map[string]any, before, after part) bool {
	return values["rate-limit"] == nil || slices.Equal(restOfRate(before), restOfRate(after))
}

// restOfRate lists what rate-limit blocks say that bindhole does not edit.
func restOfRate(options part) (rest []string) {
	for _, st := range options.block {
		if !isRateLimit(st) || len(st.parts) != 2 {
			continue
		}
		for _, inner := range st.parts[1].block {
			if !editsRate(inner.keyword()) {
				rest = append(rest, inner.String())
			}
		}
	}
	return rest
}
