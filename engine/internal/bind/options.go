package bind

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// Values has a Listen, a []string, a bool or a string for each option, or nil
	// if it is not set.
	Values   map[string]any    `json:"options"`
	ReadOnly map[string]string `json:"read_only"` // what bindhole cannot edit, as it is in the file
	Warnings []string          `json:"warnings"`
}

// Listen is the value of listen-on and listen-on-v6.
type Listen struct {
	Port      *uint16  `json:"port"` // nil for the usual one
	Addresses []string `json:"addresses"`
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
)

// knownOptions are those that bindhole can edit.
var knownOptions = []option{
	{"listen-on", listenKind, 32},
	{"listen-on-v6", listenKind, 128},
	{"allow-query", addressKind, 0},
	{"allow-transfer", addressKind, 0},
	{"recursion", boolKind, 0},
	{"version", textKind, 0},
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
	lines, err := c.Checkconf.Check(ctx, sameNames, c.Path)
	if err != nil {
		lines = []string{err.Error()}
	}
	o.Warnings = append(o.Warnings, lines...)
	return o, nil
}

// SetOptions changes the options that are in the map, or removes them if their
// value is null. It returns a line about each change.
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
	f, block, err := root.options()
	if err != nil {
		return nil, err
	}
	next, changes, err := f.changeOptions(block, values)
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

// options returns the file with the options statement, and the block of that.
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

// readOptions sorts the options into those that bindhole can edit and the others.
// Those are there more than once, in a form that bindhole does not know, or in a
// file that is included inside of the block. With an include there that bindhole
// cannot follow, they can also be set out of its sight.
func (c *confFile) readOptions(block part) *Options {
	o := &Options{File: c.path, Values: map[string]any{}, ReadOnly: map[string]string{}, Warnings: []string{}}
	list := block.block
	var unseen []string // the includes that bindhole cannot follow, as they are written
	for _, inc := range c.includes {
		if inc.path.start < block.start || inc.path.start > block.end {
			continue
		}
		statements, missed := inc.contents()
		list = slices.Concat(list, statements)
		for _, m := range missed {
			o.Warnings = append(o.Warnings, m.err.Error())
			unseen = append(unseen, "include "+m.path.text+";")
		}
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
		// What bindhole cannot see can set an option, and listen-on more than once.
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

// changeOptions returns a new text for the file, and a line about each change.
func (c *confFile) changeOptions(block part, values map[string]json.RawMessage) (next string, changes []string, err error) {
	var names []string
	for _, opt := range knownOptions {
		names = append(names, opt.name)
	}
	for name := range values {
		if !slices.Contains(names, name) {
			return "", nil, refuse(InvalidOption, "bindhole cannot edit the option %q, only %s.", name, strings.Join(names, ", "))
		}
	}

	have := c.readOptions(block)
	want := map[string]any{}
	next = c.text
	for _, opt := range knownOptions {
		raw, ok := values[opt.name]
		if !ok {
			continue
		}
		if found, ok := have.ReadOnly[opt.name]; ok {
			return "", nil, refuse(OptionReadOnly, "bindhole cannot edit this, change it by hand: %s", found)
		}
		old := have.Values[opt.name]
		value, err := opt.parse(raw, old)
		if err != nil {
			return "", nil, refuse(InvalidOption, "Wrong %s: %v.", opt.name, err)
		}
		if reflect.DeepEqual(value, old) {
			continue
		}
		next, err = opt.set(next, value)
		if err != nil {
			return "", nil, fmt.Errorf("cannot change %s: %w", opt.name, err)
		}
		want[opt.name] = value
		if value == nil {
			changes = append(changes, opt.name+" removed")
		} else {
			changes = append(changes, opt.name+" "+opt.write(value))
		}
	}

	// All this cuts and pastes text. Make sure that it did what it should.
	if !c.differsIn(next, want) {
		return "", nil, refuse(ConfigUnsupported, "The way %s is written, bindhole cannot make this change. Make it by hand.", c.path)
	}
	return next, changes, nil
}

// differsIn tells whether a text has these values for the options, and all other
// statements of the file.
func (c *confFile) differsIn(text string, values map[string]any) bool {
	list, err := parseConf(text)
	if err != nil {
		return false
	}
	before, _ := optionsBlock(c.statements)
	after, ok := optionsBlock(list)
	if !ok || !sameExcept(c.statements, list, isOptions) ||
		!sameExcept(before.block, after.block, func(st statement) bool { _, ok := values[st.keyword()]; return ok }) {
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

// read returns the value of an option, or false if its statement has a form that
// bindhole does not know.
func (opt option) read(st statement) (value any, ok bool) {
	if !utf8.ValidString(st.String()) { // JSON could not show it
		return nil, false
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
		switch strings.ToLower(p.text) {
		case "yes", "true", "1":
			return true, true
		case "no", "false", "0":
			return false, true
		}
		return nil, false
	case textKind:
		switch text := p.value(); {
		case strings.EqualFold(p.text, "none"):
			return "none", true
		case strings.EqualFold(text, "none"): // just a text, so keep the quotes to tell it apart
			return p.text, true
		default:
			return text, strings.HasPrefix(p.text, `"`)
		}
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

// parse reads a new value. It accepts all that the old one has: BIND did so, too,
// even if it is unusual.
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
	default:
		var v string
		if dec.Decode(&v) != nil {
			return nil, errors.New("it must be a text or null")
		}
		if strings.EqualFold(v, "none") {
			return "none", nil
		}
		if v != old && (len(v) > 255 || strings.ContainsAny(v, `"\`) || strings.ContainsFunc(v, unicode.IsControl)) {
			return nil, errors.New(`it must not have more than 255 characters, quotes, backslashes, or control characters`)
		}
		return v, nil
	}
}

// checkList checks the elements of an address list that the old one does not
// have, and writes them in the usual form.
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

// checkAddress accepts an address, a network, or the name of an ACL, and a ! in
// front of them. Whether there is such an ACL is up to named-checkconf.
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

// write returns a value as it has to be in named.conf, behind the name of the
// option.
func (opt option) write(value any) string {
	switch v := value.(type) {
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
		if v == "none" { // without quotes, named does not tell its version at all
			return v
		}
		return `"` + v + `"`
	}
	return ""
}

func writeList(list []string) string { return "{ " + strings.Join(list, "; ") + "; }" }

// set changes, adds or removes an option in the text of a file that has an options
// statement. It fails if the text is not a configuration that bindhole can read.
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
