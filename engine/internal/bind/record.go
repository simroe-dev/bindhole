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

// serviceFields are those of SVCB records, and of HTTPS records, which are SVCB
// records for the web.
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

// repeats has the types whose last field can come any number of times, with how
// often it has to.
var repeats = map[string]int{"HTTPS": 0, "SVCB": 0, "TXT": 1}

// fieldsOf returns the fields of n values of data, or nil if the type cannot
// have that many.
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

// read turns a word of a zone file into a value.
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

// check turns the input of a user into a value.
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

// write turns a value into a word of a zone file.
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

// parse checks a value that means the same everywhere, and returns it in its
// usual spelling.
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

// parseSeconds reads a time like 5400 or 1h30m.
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

// parseParam reads a parameter like alpn=h2,h3. The value can be in quotes, but
// cannot have anything that would need them.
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

// unescape reads the first character of a word. It can have the form \X, or
// \DDD with the decimal number of a byte.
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

// unquote returns the text that a word stands for. Texts that are not UTF-8 are
// an error, as JSON cannot hold them.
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

// splitText cuts a text into pieces of at most 255 bytes, the limit for one
// string in a TXT record. It does not cut characters.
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

// fullName reads a name from a zone file. The result ends with a dot and spells
// special characters the way BIND does.
func fullName(word, origin string) (string, error) {
	switch word {
	case "@":
		return origin, nil
	case ".":
		return ".", nil
	}
	var b strings.Builder
	dot := true // the last character was one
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

// splitName returns the labels of a name, and whether it ends with a dot. A dot
// after a backslash is part of its label.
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

// relative returns the shortest way to write a full name in a zone file. A name
// outside of the origin stays as it is.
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

// What users can enter is less than what BIND accepts. The slash is for the
// delegation of small networks (RFC 2317).
var (
	labelForm   = regexp.MustCompile(`^` + label + `$`)
	ownerForm   = regexp.MustCompile(`^(?:\*|` + label + `)$`)
	mailboxForm = regexp.MustCompile(`^(?:[A-Za-z0-9_+-]|\\\.){1,63}$`)
)

// checkName checks the spelling of a name and returns it in full. Its first
// label can have a form of its own.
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

// checkOwner checks the name of a record.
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

// checkTarget checks a name that a record points to. BIND has no objection to
// 10.0.0.1 or mail.example.net here, but reads them as names in this zone.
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

// digestSizes has the bytes of the digests in the records that have one, by the
// value in front of the digest, which says how it was made.
var digestSizes = map[string]map[string]int{
	"DS":    {"1": 20, "2": 32, "4": 48},
	"SSHFP": {"1": 20, "2": 32},
	"TLSA":  {"1": 32, "2": 64},
}

// checkDigest refuses a digest of the wrong length. BIND takes any length in a
// TLSA record, and says little about it in the others.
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
	return refuse(InvalidRecord, "Wrong %s: with %s %s, it has %d hex digits, not %d.",
		list[n-1].label, list[n-2].label, rec.Data[n-2], 2*size, len(rec.Data[n-1]))
}
