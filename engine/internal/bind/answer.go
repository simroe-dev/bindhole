package bind

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Dig asks named what it answers, with the dig command.
type Dig struct {
	Path    string
	Account *Account
}

// Answer is what named answers to one query.
type Answer struct {
	Server        string     `json:"server"`        // that was asked, like 127.0.0.1:53
	Status        string     `json:"status"`        // like NOERROR, NXDOMAIN or REFUSED
	Authoritative bool       `json:"authoritative"` // false for a referral to another server
	Records       []Answered `json:"records"`
	Authority     []Answered `json:"authority"` // without records: the SOA or NS records
}

// Answered is a record as dig writes it.
type Answered struct {
	Name string `json:"name"`
	TTL  uint32 `json:"ttl"`
	Type string `json:"type"`
	Data string `json:"data"`
}

const digTimeout = 10 * time.Second

var digRecord = regexp.MustCompile(`^(\S+)\s+(\d+)\s+\S+\s+(\S+)\s+(.*)$`)

// Ask sends one query for a name of the zone to server. It uses TCP, which rate
// limiting leaves alone, and does not ask for recursion.
func (d Dig) Ask(
	ctx context.Context, server netip.AddrPort, zone, name, rtype string,
) (Answer, error) {
	rtype = strings.ToUpper(rtype)
	if _, ok := fields[rtype]; !ok {
		return Answer{}, refuse(InvalidRecord, "bindhole cannot ask for the type %q.", rtype)
	}
	owner, err := checkOwner(name, zone+".")
	if err != nil {
		return Answer{}, refuse(InvalidRecord, "Wrong name: %v.", err)
	}
	ctx, cancel := context.WithTimeout(ctx, digTimeout)
	defer cancel()
	// -r ignores .digrc, and -q and -t keep the two from being read as options.
	out, err := program{"dig", d.Path, d.Account}.command(ctx, "-r", "@"+server.Addr().String(),
		"-p", strconv.Itoa(int(server.Port())), "+tcp", "+norecurse", "+tries=1", "+time=5",
		"+noall", "+comments", "+answer", "+authority", "-q", owner, "-t", rtype).CombinedOutput()
	if err != nil {
		return Answer{}, digError(server, out, err)
	}
	answer, err := parseDig(string(out))
	answer.Server = server.String()
	return answer, err
}

// digError tells a named that does not answer, which dig reports with 9, from a
// dig that does not work.
func digError(server netip.AddrPort, out []byte, err error) error {
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 9 {
		return fmt.Errorf("run dig: %w: %s", err, strings.TrimSpace(string(out)))
	}
	reason := "no reply"
	for line := range strings.Lines(string(out)) {
		text, ok := strings.CutPrefix(strings.TrimSpace(line), ";; ")
		if ok && text != "no servers could be reached" {
			reason = strings.TrimSuffix(text, ".")
			break
		}
	}
	return refuse(NoAnswer, "named does not answer at %s: %s.", server, reason)
}

// parseDig reads the header and the sections that +comments, +answer and
// +authority print.
func parseDig(out string) (Answer, error) {
	a := Answer{Records: []Answered{}, Authority: []Answered{}}
	var section *[]Answered
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, ";; ->>HEADER<<-"):
			_, rest, _ := strings.Cut(line, "status: ")
			a.Status, _, _ = strings.Cut(rest, ",")
		case strings.HasPrefix(line, ";; flags:"):
			flags, _, _ := strings.Cut(strings.TrimPrefix(line, ";; flags:"), ";")
			a.Authoritative = slices.Contains(strings.Fields(flags), "aa")
		case line == ";; ANSWER SECTION:":
			section = &a.Records
		case line == ";; AUTHORITY SECTION:":
			section = &a.Authority
		case line == "" || strings.HasPrefix(line, ";"):
			section = nil
		case section != nil:
			m := digRecord.FindStringSubmatch(line)
			if m == nil {
				return Answer{}, fmt.Errorf("cannot read the record that dig printed: %q", line)
			}
			ttl, _ := strconv.ParseUint(m[2], 10, 32) // digits, as the pattern matched
			record := Answered{Name: m[1], TTL: uint32(ttl), Type: m[3], Data: m[4]}
			*section = append(*section, record)
		}
	}
	if a.Status == "" {
		return Answer{}, fmt.Errorf("dig printed no status: %q", out)
	}
	// With records, named only adds its own NS records, which say nothing new.
	if len(a.Records) > 0 {
		a.Authority = []Answered{}
	}
	return a, nil
}

var loopback4 = netip.AddrFrom4([4]byte{127, 0, 0, 1})

// LocalAddress is where named takes queries from this server. If named.conf
// does not tell, it is the usual one, and a query shows whether that works.
func (c *NamedConf) LocalAddress() netip.AddrPort {
	usual := netip.AddrPortFrom(loopback4, 53)
	root, err := loadConf(c.Path)
	if err != nil {
		return usual
	}
	f, block, err := root.options()
	if err != nil {
		return usual
	}
	values := f.readOptions(block).Values
	if addr, ok := listenAddress(values["listen-on"], loopback4); ok {
		return addr
	}
	if addr, ok := listenAddress(values["listen-on-v6"], netip.IPv6Loopback()); ok {
		return addr
	}
	return usual
}

// listenAddress picks from a listen-on value an address that this server can
// reach. Without such an option, named listens on all addresses.
func listenAddress(value any, loopback netip.Addr) (netip.AddrPort, bool) {
	listen, set := value.(Listen)
	if !set {
		return netip.AddrPortFrom(loopback, 53), true
	}
	port := uint16(53)
	if listen.Port != nil {
		port = *listen.Port
	}
	for _, element := range listen.Addresses {
		if addr, ok := reachable(element, loopback); ok {
			return netip.AddrPortFrom(addr, port), true
		}
	}
	return netip.AddrPort{}, false
}

// reachable says which address a server can ask for an element of an address
// list. Names of ACLs and negated elements do not say.
func reachable(element string, loopback netip.Addr) (netip.Addr, bool) {
	if element == "any" || element == "localhost" {
		return loopback, true
	}
	if network, err := netip.ParsePrefix(element); err == nil {
		return loopback, network.Contains(loopback)
	}
	addr, err := netip.ParseAddr(element)
	return addr, err == nil && addr.BitLen() == loopback.BitLen()
}
