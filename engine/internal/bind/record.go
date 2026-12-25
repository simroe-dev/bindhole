package bind

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"bindhole/engine/internal/refusal"
)

// Record is a resource record of a zone.
type Record struct {
	ID   string  `json:"id"`
	Name string  `json:"name"` // without the zone, "@" for the zone itself
	TTL  *uint32 `json:"ttl"`  // nil for the default TTL of the zone
	Type string  `json:"type"`
	// Data has what follows the type in a zone file, word by word. Names are
	// in full, with the dot at the end. Texts have no quotes and no escapes.
	Data []string `json:"data"`
	// ReadOnly marks a record that bindhole lists but cannot edit. Its data are
	// as written in the file.
	ReadOnly bool `json:"read_only,omitempty"`
}

// String returns the record on one line, for the log.
func (r Record) String() string {
	words := []string{r.Name}
	if r.TTL != nil {
		words = append(words, strconv.FormatUint(uint64(*r.TTL), 10))
	}
	return strings.Join(append(append(words, r.Type), r.Data...), " ")
}

// maxTTL is the limit of RFC 2181. BIND takes a larger TTL for zero.
const maxTTL = math.MaxInt32

// kind is what a word of the record data stands for.
type kind int

const (
	host    kind = iota // a domain name
	mailbox             // a mail address in the form of a domain name
	ipv4
	ipv6
	num8
	num16
	num32
	seconds
	tag
	text
	charString  // a text of at most 255 bytes
	hexadecimal // a number that a zone file can have in pieces
	param       // of an SVCB record, like port=443
)

type field struct {
	label string
	kind  kind
}

// serviceFields serve SVCB records and HTTPS, their form for the web.
var serviceFields = []field{{"priority", num16}, {"target", host}, {"parameter", param}}

// fields has the record types that bindhole can edit.
var fields = map[string][]field{
	"A":     {{"address", ipv4}},
	"AAAA":  {{"address", ipv6}},
	"CAA":   {{"flags", num8}, {"tag", tag}, {"value", text}},
	"CNAME": {{"target", host}},
	"DS":    {{"key tag", num16}, {"algorithm", num8}, {"digest type", num8}, {"digest", hexadecimal}},
	"HTTPS": serviceFields,
	"MX":    {{"preference", num16}, {"mail server", host}},
	"NAPTR": {{"order", num16}, {"preference", num16}, {"flags", charString},
		{"services", charString}, {"regexp", charString}, {"replacement", host}},
	"NS":  {{"name server", host}},
	"PTR": {{"target", host}},
	"SOA": {{"mname", host}, {"rname", mailbox}, {"serial", num32},
		{"refresh", seconds}, {"retry", seconds}, {"expire", seconds}, {"minimum", seconds}},
	"SRV":   {{"priority", num16}, {"weight", num16}, {"port", num16}, {"target", host}},
	"SSHFP": {{"algorithm", num8}, {"fingerprint type", num8}, {"fingerprint", hexadecimal}},
	"SVCB":  serviceFields,
	"TLSA": {{"usage", num8}, {"selector", num8}, {"matching type", num8},
		{"certificate data", hexadecimal}},
	"TXT": {{"text", text}},
}

// repeats has the types whose last field repeats, with its minimum count.
var repeats = map[string]int{"HTTPS": 0, "SVCB": 0, "TXT": 1}

// fieldsOf returns nil if the type cannot have n values.
func fieldsOf(rrtype string, n int) []field {
	list := fields[rrtype]
	least, ok := repeats[rrtype]
	switch last := len(list) - 1; {
	case ok && n >= last+least:
		return append(slices.Clip(list[:last]), slices.Repeat(list[last:], n-last)...)
	case !ok && n == len(list):
		return list
	}
	return nil
}

func (k kind) read(word, origin string) (string, error) {
	if k == text || k == charString {
		return unquote(word)
	}
	if word[0] == '"' {
		return "", errors.New("quotes in the wrong place")
	}
	if k == host || k == mailbox {
		return fullName(word, origin)
	}
	return k.parse(word)
}

// check is for user input, which is judged more strictly than zone files.
func (k kind) check(input, zone string) (string, error) {
	switch k {
	case host:
		return checkTarget(input, zone, labelForm)
	case mailbox:
		if user, domain, ok := strings.Cut(input, "@"); ok && user != "" {
			return "", fmt.Errorf("write %s.%s. for %s", strings.ReplaceAll(user, ".", `\.`), domain, input)
		}
		return checkTarget(input, zone, mailboxForm)
	case text, charString:
		if strings.ContainsFunc(input, unicode.IsControl) {
			return "", errors.New("line ends and other control characters are not possible")
		}
		if k == charString && len(input) > 255 {
			return "", errors.New("it is longer than 255 bytes")
		}
		return input, nil
	}
	return k.parse(input)
}

func (k kind) write(value, origin string) string {
	switch k {
	case host, mailbox:
		return relative(value, origin)
	case text, charString:
		return quote(value)
	}
	return value
}

var tagForm = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// parse handles the kinds that need no origin, and returns the usual spelling.
func (k kind) parse(value string) (string, error) {
	switch k {
	case ipv4:
		if addr, err := netip.ParseAddr(value); err == nil && addr.Is4() {
			return addr.String(), nil
		}
		return "", fmt.Errorf("%q is not an IPv4 address", value)
	case ipv6:
		if addr, err := netip.ParseAddr(value); err == nil && addr.Is6() && addr.Zone() == "" {
			return addr.String(), nil
		}
		return "", fmt.Errorf("%q is not an IPv6 address", value)
	case tag:
		if !tagForm.MatchString(value) {
			return "", fmt.Errorf("%q has something other than letters and digits", value)
		}
		return value, nil
	case seconds:
		n, err := parseSeconds(value)
		return strconv.FormatUint(uint64(n), 10), err
	case hexadecimal:
		digits := strings.Join(strings.Fields(value), "")
		if _, err := hex.DecodeString(digits); err != nil || digits == "" {
			return "", fmt.Errorf("%q is not an even number of hex digits", value)
		}
		return strings.ToUpper(digits), nil
	case param:
		return parseParam(value)
	}
	bits := map[kind]int{num8: 8, num16: 16, num32: 32}[k]
	n, err := strconv.ParseUint(value, 10, bits)
	if err != nil {
		return "", fmt.Errorf("%q is not a number from 0 to %d", value, uint64(1)<<bits-1)
	}
	return strconv.FormatUint(n, 10), nil
}

// parseSeconds also reads BIND's units, like 1h30m.
func parseSeconds(word string) (uint32, error) {
	if n, err := strconv.ParseUint(word, 10, 32); err == nil {
		return uint32(n), nil
	}
	if word == "" {
		return 0, errors.New("the time is missing")
	}
	units := map[byte]uint64{'s': 1, 'm': 60, 'h': 3600, 'd': 24 * 3600, 'w': 7 * 24 * 3600}
	var total uint64
	for rest := word; rest != ""; {
		digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
		n, err := strconv.ParseUint(rest[:digits], 10, 32)
		if err != nil || digits == len(rest) || units[rest[digits]|0x20] == 0 {
			return 0, fmt.Errorf("%q is not a time", word)
		}
		total += n * units[rest[digits]|0x20]
		if total > math.MaxUint32 {
			return 0, fmt.Errorf("%q is too long a time", word)
		}
		rest = rest[digits+1:]
	}
	return uint32(total), nil
}

var paramKey = regexp.MustCompile(`^[a-z0-9-]+$`)

// parseParam takes quoted values, but none that need quotes, as bindhole writes
// them without.
func parseParam(input string) (string, error) {
	key, value, _ := strings.Cut(input, "=")
	if len(value) > 1 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	special := func(c rune) bool { return c <= ' ' || c > '~' || strings.ContainsRune(`"();\`, c) }
	if !paramKey.MatchString(key) || strings.ContainsFunc(value, special) {
		return "", fmt.Errorf("%q is not a parameter like port=443", input)
	}
	if value == "" {
		return key, nil
	}
	return key + "=" + value, nil
}

// unescape reads one character, maybe escaped as \X, or as \DDD, a byte in
// decimal.
func unescape(word string) (c byte, length int, err error) {
	switch {
	case word[0] != '\\':
		return word[0], 1, nil
	case len(word) > 1 && (word[1] < '0' || word[1] > '9'):
		return word[1], 2, nil
	case len(word) >= 4:
		if n, err := strconv.ParseUint(word[1:4], 10, 8); err == nil {
			return byte(n), 4, nil
		}
	}
	return 0, 0, fmt.Errorf("bad escape in %s", word)
}

// unquote refuses text that is not UTF-8, as JSON cannot hold it.
func unquote(word string) (string, error) {
	if word[0] == '"' {
		word = word[1 : len(word)-1]
	}
	var b strings.Builder
	for word != "" {
		c, n, err := unescape(word)
		if err != nil {
			return "", err
		}
		b.WriteByte(c)
		word = word[n:]
	}
	if !utf8.ValidString(b.String()) {
		return "", errors.New("not a UTF-8 text")
	}
	return b.String(), nil
}

func quote(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range []byte(value) {
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < ' ' || c == 0x7f:
			fmt.Fprintf(&b, `\%03d`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// splitText cuts at 255 bytes, the limit of a TXT string, but never inside a
// character.
func splitText(value string) []string {
	var pieces []string
	for len(value) > 255 {
		n := 255
		for !utf8.RuneStart(value[n]) {
			n--
		}
		pieces = append(pieces, value[:n])
		value = value[n:]
	}
	return append(pieces, value)
}

// fullName returns a name in full, special characters spelled as BIND does.
func fullName(word, origin string) (string, error) {
	switch word {
	case "@":
		return origin, nil
	case ".":
		return ".", nil
	}
	var b strings.Builder
	dot := true // so that a leading dot is an empty label
	for i := 0; i < len(word); {
		if word[i] == '.' {
			if dot {
				return "", fmt.Errorf("%s has an empty label", word)
			}
			b.WriteByte('.')
			dot = true
			i++
			continue
		}
		c, n, err := unescape(word[i:])
		if err != nil {
			return "", err
		}
		switch {
		case strings.IndexByte(`"().;\@$`, c) >= 0:
			b.WriteByte('\\')
			b.WriteByte(c)
		case c <= ' ' || c >= 0x7f:
			fmt.Fprintf(&b, `\%03d`, c)
		default:
			b.WriteByte(c)
		}
		dot = false
		i += n
	}
	if !dot {
		b.WriteByte('.')
		if origin != "." {
			b.WriteString(origin)
		}
	}
	return b.String(), nil
}

// splitName splits at dots, except escaped ones, and reports a final dot.
func splitName(name string) (labels []string, full bool) {
	start := 0
	for i := 0; i < len(name); i++ {
		switch name[i] {
		case '\\':
			i++
		case '.':
			labels = append(labels, name[start:i])
			start = i + 1
		}
	}
	if start < len(name) {
		return append(labels, name[start:]), false
	}
	return labels, true
}

// relative shortens a full name as far as the origin allows.
func relative(name, origin string) string {
	if strings.EqualFold(name, origin) {
		return "@"
	}
	if origin == "." {
		return strings.TrimSuffix(name, ".")
	}
	for i := 0; i < len(name); i++ {
		switch name[i] {
		case '\\':
			i++
		case '.':
			if strings.EqualFold(name[i+1:], origin) {
				return name[:i]
			}
		}
	}
	return name
}

const label = `[A-Za-z0-9_](?:[A-Za-z0-9_/-]{0,61}[A-Za-z0-9_])?`

// Users get less than BIND accepts. The slash is for delegating small networks
// (RFC 2317).
var (
	labelForm   = regexp.MustCompile(`^` + label + `$`)
	ownerForm   = regexp.MustCompile(`^(?:\*|` + label + `)$`)
	mailboxForm = regexp.MustCompile(`^(?:[A-Za-z0-9_+-]|\\\.){1,63}$`)
)

// checkName returns name in full; first is the form that its first label needs.
func checkName(name, zone string, first *regexp.Regexp) (string, error) {
	if name == "@" {
		return zone, nil
	}
	labels, full := splitName(name)
	for i, l := range labels {
		if i == 0 && !first.MatchString(l) || i > 0 && !labelForm.MatchString(l) {
			return "", fmt.Errorf("%q is not a valid name", name)
		}
	}
	switch {
	case len(labels) == 0:
		return "", errors.New("the name is missing")
	case !full:
		name += "." + zone
	}
	if len(name) > 254 {
		return "", fmt.Errorf("the name %s is too long", name)
	}
	return name, nil
}

func checkOwner(name, zone string) (string, error) {
	full, err := checkName(name, zone, ownerForm)
	if err != nil {
		return "", err
	}
	if relative(full, zone) == full {
		return "", fmt.Errorf("%q is not in this zone", name)
	}
	if full != name && relative(name+".", zone) != name+"." {
		return "", forgottenDot(name, full)
	}
	return full, nil
}

// checkTarget refuses what BIND accepts but reads as a name in this zone, like
// 10.0.0.1 or mail.example.net without a final dot.
func checkTarget(name, zone string, first *regexp.Regexp) (string, error) {
	if name == "." { // means "no such service" in MX and SRV records
		return name, nil
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return "", fmt.Errorf("%s is an address, but this must be a name", name)
	}
	full, err := checkName(name, zone, first)
	if err != nil {
		return "", err
	}
	if labels, ok := splitName(name); !ok && len(labels) > 1 {
		return "", forgottenDot(name, full)
	}
	return full, nil
}

func forgottenDot(name, full string) error {
	return fmt.Errorf("%s needs a dot at the end, as it would mean %s without one", name, full)
}

// digestSizes gives digest lengths in bytes, by the value before the digest,
// which names the algorithm.
var digestSizes = map[string]map[string]int{
	"DS":    {"1": 20, "2": 32, "4": 48},
	"SSHFP": {"1": 20, "2": 32},
	"TLSA":  {"1": 32, "2": 64},
}

// checkDigest is needed as BIND takes any digest length in TLSA records, and
// says little about it in others.
func checkDigest(rec record) error {
	sizes, ok := digestSizes[rec.Type]
	if !ok {
		return nil
	}
	list, n := fields[rec.Type], len(rec.Data)
	size := sizes[rec.Data[n-2]]
	if size == 0 || len(rec.Data[n-1]) == 2*size {
		return nil
	}
	return refusal.New(refusal.InvalidRecord, "Wrong %s: with %s %s, it has %d hex digits, not %d.",
		list[n-1].label, list[n-2].label, rec.Data[n-2], 2*size, len(rec.Data[n-1]))
}

// Question checks a name of a zone and a record type for a query, and returns the full name
// and the type as dig takes them.
func Question(zone, name, rtype string) (owner, asked string, err error) {
	asked = strings.ToUpper(rtype)
	if _, ok := fields[asked]; !ok {
		return "", "", refusal.New(refusal.InvalidRecord, "bindhole cannot ask for the type %q.", asked)
	}
	owner, err = checkOwner(name, zone+".")
	if err != nil {
		return "", "", refusal.New(refusal.InvalidRecord, "Wrong name: %v.", err)
	}
	return owner, asked, nil
}
