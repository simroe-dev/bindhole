package namedconf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// optionKind is what an option takes. A value of nil means that it is not set, which these
// methods never see.
type optionKind interface {
	// read fails for a form that bindhole does not know.
	read(st statement) (value any, ok bool)
	// parse accepts whatever old has, as BIND accepted it, however unusual.
	parse(raw json.RawMessage, old any) (any, error)
	write(value any) string
	// change returns text with value in the place of the one of st, a statement in text.
	change(text string, st statement, value any) (string, error)
}

// listenKind has a Listen.
type listenKind struct{ bits int } // how long an address has to be

func (k listenKind) read(st statement) (value any, ok bool) {
	parts := st.parts[1:]
	var port *uint16
	if len(parts) == 3 && strings.EqualFold(parts[0].text, "port") {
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
	return Listen{port, elements(parts[0])}, parts[0].block != nil
}

func (k listenKind) parse(raw json.RawMessage, old any) (any, error) {
	var v Listen
	if decodeStrict(raw, &v) != nil {
		return nil, errors.New(`it must look like {"port": 53, "addresses": ["any"]}, or be null`)
	}
	if v.Port != nil && *v.Port == 0 {
		return nil, errors.New("0 is not a port")
	}
	before, _ := old.(Listen)
	return v, checkList(v.Addresses, before.Addresses, k.bits)
}

func (listenKind) write(value any) string {
	v := value.(Listen)
	if v.Port != nil {
		return fmt.Sprintf("port %d %s", *v.Port, writeList(v.Addresses))
	}
	return writeList(v.Addresses)
}

func (listenKind) change(text string, st statement, value any) (string, error) {
	v := value.(Listen)
	last := st.parts[len(st.parts)-1]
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

// addressKind has a list of strings.
type addressKind struct{}

func (addressKind) read(st statement) (value any, ok bool) {
	if len(st.parts) != 2 {
		return nil, false
	}
	return elements(st.parts[1]), st.parts[1].block != nil
}

func (addressKind) parse(raw json.RawMessage, old any) (any, error) {
	var v []string
	if decodeStrict(raw, &v) != nil {
		return nil, errors.New(`it must be a list like ["localhost", "192.0.2.0/24"], or null`)
	}
	before, _ := old.([]string)
	return v, checkList(v, before, 0)
}

func (addressKind) write(value any) string { return writeList(value.([]string)) }

func (addressKind) change(text string, st statement, value any) (string, error) {
	return changeList(text, st.parts[len(st.parts)-1], value.([]string)), nil
}

type boolKind struct{}

func (boolKind) read(st statement) (value any, ok bool) {
	if len(st.parts) != 2 {
		return nil, false
	}
	return parseBool(st.parts[1].text)
}

func (boolKind) parse(raw json.RawMessage, _ any) (any, error) {
	var v bool
	if decodeStrict(raw, &v) != nil {
		return nil, errors.New("it must be true, false or null")
	}
	return v, nil
}

func (boolKind) write(value any) string {
	if value.(bool) {
		return "yes"
	}
	return "no"
}

func (k boolKind) change(text string, st statement, value any) (string, error) {
	return changeWord(text, st, k.write(value)), nil
}

// textKind has a string. The words are what it takes without quotes, such as none, which
// makes named answer nothing.
type textKind struct{ words []string }

func (k textKind) keyword(s string) (string, bool) {
	i := slices.IndexFunc(k.words, func(w string) bool { return strings.EqualFold(w, s) })
	if i < 0 {
		return "", false
	}
	return k.words[i], true
}

func (k textKind) read(st statement) (value any, ok bool) {
	if len(st.parts) != 2 {
		return nil, false
	}
	p := st.parts[1]
	if word, ok := k.keyword(p.text); ok {
		return word, true
	}
	text := p.value()
	if _, ok := k.keyword(text); ok { // a quoted keyword is a text: the quotes tell it apart
		return p.text, true
	}
	return text, strings.HasPrefix(p.text, `"`)
}

func (k textKind) parse(raw json.RawMessage, old any) (any, error) {
	var v string
	if decodeStrict(raw, &v) != nil {
		return nil, errors.New("it must be a text or null")
	}
	if word, ok := k.keyword(v); ok {
		return word, nil
	}
	unsafe := strings.ContainsAny(v, `"\`) || strings.ContainsFunc(v, unicode.IsControl)
	if v != old && (len(v) > 255 || unsafe) {
		return nil, errors.New(`it must not have more than 255 characters, quotes, backslashes, or control characters`)
	}
	return v, nil
}

func (k textKind) write(value any) string {
	v := value.(string)
	if _, ok := k.keyword(v); ok { // without quotes, it is not a text
		return v
	}
	return `"` + v + `"`
}

func (k textKind) change(text string, st statement, value any) (string, error) {
	return changeWord(text, st, k.write(value)), nil
}

// rateKind has a RateLimit.
type rateKind struct{}

func (rateKind) read(st statement) (value any, ok bool) { return readRate(st) }

func (rateKind) parse(raw json.RawMessage, old any) (any, error) {
	var v RateLimit
	if decodeStrict(raw, &v) != nil {
		return nil, errors.New(`it must look like {"responses_per_second": 10}, or be null`)
	}
	if n := v.ResponsesPerSecond; v != old && (n < 1 || n > 1000) {
		return nil, errors.New("responses_per_second must be from 1 to 1000")
	}
	return v, nil
}

func (rateKind) write(value any) string {
	v := value.(RateLimit)
	list := []string{fmt.Sprintf("responses-per-second %d", v.ResponsesPerSecond)}
	if v.LogOnly {
		list = append(list, "log-only yes")
	}
	return writeList(list)
}

func (rateKind) change(text string, _ statement, value any) (string, error) {
	return setRate(text, value.(RateLimit))
}

func elements(p part) []string {
	list := []string{}
	for _, element := range p.block {
		list = append(list, element.String())
	}
	return list
}

func decodeStrict(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func changeWord(text string, st statement, word string) string {
	last := st.parts[len(st.parts)-1]
	if last.start == st.parts[0].end { // version"x"
		word = " " + word
	}
	if strings.HasPrefix(text[last.end:], "/*") { // version "x"/* y */
		word += " "
	}
	return replacePart(text, last, word)
}

// Unaddable returns an entry of a list option that bindhole would refuse to add, such as a key,
// if there is one: then the value cannot be set on another server.
func (o *Options) Unaddable(name string) (string, bool) {
	list, _ := o.Values[name].([]string)
	for _, element := range list {
		if _, err := checkAddress(element, 0); err != nil {
			return element, true
		}
	}
	return "", false
}

// checkList checks the elements that are new, and puts them in the usual form.
func checkList(list, old []string, bits int) error {
	if len(list) == 0 && (list == nil || old == nil || len(old) > 0) {
		return errors.New(`the list is empty. If you mean no address at all, use ["none"]`)
	}
	for i, element := range list {
		if slices.Contains(old, element) {
			continue
		}
		checked, err := checkAddress(element, bits)
		if err != nil {
			return err
		}
		list[i] = checked
	}
	return nil
}

var aclName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// checkAddress takes an address, network or ACL name, maybe negated with !.
// named-checkconf checks that the ACL exists. With bits, an address needs that length.
func checkAddress(element string, bits int) (string, error) {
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
	if bits != 0 && bits != addr.BitLen() {
		return "", fmt.Errorf("%s does not work here, listen-on is for IPv4 and listen-on-v6 for IPv6", rest)
	}
	return strings.TrimSuffix(element, rest) + checked, nil
}
