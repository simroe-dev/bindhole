// Package querylog reads the queries that BIND logs, from the journal.
package querylog

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"bindhole/engine/internal/program"
)

const journalTimeout = 15 * time.Second

// Journal reads the query log of named, which journald keeps.
type Journal struct {
	Path    string           // journalctl
	Unit    string           // the systemd unit of named
	Account *program.Account // may read the journal
}

// Query is a line of the query log.
type Query struct {
	Time   time.Time `json:"time"`
	Client string    `json:"client"` // its address
	Name   string    `json:"name"`
	Type   string    `json:"type"`
	Flags  string    `json:"flags"` // like +E(0)K, as named writes them
}

// queryLine reads a line like
// client @0x7f 192.0.2.1#53/key k (a.test): view v: query: a.test IN A +E(0) (192.0.2.53)
// Names have no spaces, as named escapes them.
var queryLine = regexp.MustCompile(`client (?:@\S+ )?([^\s#]+)#\d+(?:/key \S+)? \(\S*\):` +
	`(?: view \S+:)? query: (\S+) \S+ (\S+) (\S+) \(`)

// Queries returns the newest queries of the last day, newest first and at most
// limit of them. A zone limits them to names in it; it is in lower case.
func (j Journal) Queries(ctx context.Context, zone string, limit int) ([]Query, error) {
	pattern := "query: "
	if zone != "" {
		pattern += `(\S+\.)?` + regexp.QuoteMeta(zone) + " "
	}
	return j.search(ctx, "-24h", pattern, limit)
}

// Recent returns the queries of the last hour that match pattern, newest first and at most
// limit of them.
func (j Journal) Recent(ctx context.Context, pattern string, limit int) ([]Query, error) {
	return j.search(ctx, "-1h", pattern, limit)
}

func (j Journal) search(ctx context.Context, since, pattern string, limit int) ([]Query, error) {
	// Some resolvers mix the case of names. Without the flag, journalctl only ignores
	// case if the pattern has no capital letter, and \S has one.
	journalctl := program.Command{Name: "journalctl", Path: j.Path, Account: j.Account}
	out, err := program.Run(ctx, journalTimeout, journalctl,
		"--unit", j.Unit, "--quiet", "--no-pager", "--case-sensitive=false",
		"--output", "json", "--output-fields", "MESSAGE",
		"--since", since, "--reverse", "--lines", strconv.Itoa(limit), "--grep", pattern)
	// journalctl exits with 1, and says nothing, if no line matches.
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return []Query{}, nil
	}
	if errors.Is(err, program.ErrNoAnswer) {
		return nil, errors.New("journalctl: the journal took too long to read")
	}
	if err != nil {
		return nil, err
	}
	return parseQueries(out), nil
}

func parseQueries(out string) []Query {
	queries := []Query{}
	for line := range strings.Lines(out) {
		var entry struct {
			Message string `json:"MESSAGE"`
			Micros  int64  `json:"__REALTIME_TIMESTAMP,string"`
		}
		// MESSAGE is not a string if it has bytes that are no text.
		if json.Unmarshal([]byte(line), &entry) != nil {
			continue
		}
		if m := queryLine.FindStringSubmatch(entry.Message); m != nil {
			queries = append(queries, Query{
				Time:   time.UnixMicro(entry.Micros).UTC(),
				Client: m[1],
				Name:   m[2],
				Type:   m[3],
				Flags:  m[4],
			})
		}
	}
	return queries
}
