package program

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

	"bindhole/engine/internal/refusal"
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

// Ask sends one query for a full name and type to server. It uses TCP, which rate limiting
// leaves alone, and does not ask for recursion.
func (d Dig) Ask(ctx context.Context, server netip.AddrPort, name, rtype string) (Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, digTimeout)
	defer cancel()
	// -r ignores .digrc, and -q and -t keep the two from being read as options.
	out, err := Command{"dig", d.Path, d.Account}.Cmd(ctx, "-r", "@"+server.Addr().String(),
		"-p", strconv.Itoa(int(server.Port())), "+tcp", "+norecurse", "+tries=1", "+time=5",
		"+noall", "+comments", "+answer", "+authority", "-q", name, "-t", rtype).CombinedOutput()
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
	return refusal.New(refusal.NoAnswer, "named does not answer at %s: %s.", server, reason)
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
