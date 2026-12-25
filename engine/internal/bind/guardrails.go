package bind

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/refusal"
)

const (
	listed        = 5    // names in a sentence of a refusal
	maxLogMatches = 1000 // of the query log, newest first
	// maxPattern is about how long the regular expression of one search is: journalctl takes
	// it as one argument, and it has a limit once compiled.
	maxPattern = 16 << 10
)

// Confirmed returns Zones for a change that the user has confirmed: it goes past the guardrails,
// though not past locks.
func (s *Zones) Confirmed() *Zones {
	confirmed := *s
	confirmed.confirmed = true
	return &confirmed
}

// checkGuardrails refuses a change that looks like a mistake, until the user confirms it. after
// is nil if the whole zone goes.
func (s *Zones) checkGuardrails(ctx context.Context, before, after *Zone) error {
	if s.confirmed {
		return nil
	}
	var broken []string
	if after != nil { // a deleted zone takes its CNAMEs and delegations with it
		broken = append(broken, hiddenRecords(before, after)...)
		broken = append(broken, danglingCNAMEs(before, after)...)
	}
	if s.Journal != nil {
		broken = append(broken, s.stillQueried(ctx, before, after)...)
	}
	if len(broken) == 0 {
		return nil
	}
	return refusal.New(refusal.Guardrail, "%s Confirm the change to make it anyway.", strings.Join(broken, " "))
}

// sentence says what breaks one guardrail, or nothing.
func sentence(lead string, items []string) []string {
	if len(items) == 0 {
		return nil
	}
	slices.Sort(items)
	items = slices.Compact(items)
	text := lead + ": " + strings.Join(items[:min(len(items), listed)], ", ")
	if more := len(items) - listed; more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return []string{text + "."}
}

// nameIndex tells what a zone has at a name, without a search of all records each time.
type nameIndex struct {
	cuts    []string        // the delegated names
	records map[string]bool // names with records, in lower case
	above   map[string]bool // names with records below them
}

func indexOf(z *Zone) nameIndex {
	x := nameIndex{cuts: z.delegations(), records: map[string]bool{}, above: map[string]bool{}}
	for _, rec := range z.records {
		name := strings.ToLower(rec.name)
		x.records[name] = true
		for up := parent(name); len(up) >= len(z.name); up = parent(up) {
			x.above[up] = true
		}
	}
	return x
}

// parent is a name without its first label.
func parent(name string) string {
	_, rest, _ := strings.Cut(name, ".")
	return rest
}

func atOrBelow(name, top string) bool {
	return name == top || strings.HasSuffix(name, "."+top)
}

// resolves reports whether a client gets something for a name of the zone.
func (x nameIndex) resolves(name string) bool {
	delegated := slices.ContainsFunc(x.cuts, func(cut string) bool { return atOrBelow(name, cut) })
	if delegated || x.records[name] {
		return true // another server answers, or this one has records
	}
	if x.above[name] {
		return false // an empty name, which no wildcard covers
	}
	encloser := parent(name)
	for encloser != "" && !x.records[encloser] && !x.above[encloser] {
		encloser = parent(encloser)
	}
	return x.records["*."+encloser]
}

// nsTargets are the names whose addresses a referral may need.
func nsTargets(z *Zone) map[string]bool {
	targets := map[string]bool{}
	for _, rec := range z.records {
		if rec.Type == "NS" && !rec.ReadOnly { // else its data may be missing
			targets[strings.ToLower(rec.Data[0])] = true
		}
	}
	return targets
}

// hiddenBy returns the delegation that has named refer clients elsewhere instead of answering
// with rec. The NS and DS records of a delegation and its glue are what the referral has.
func hiddenBy(rec record, cuts []string, glue map[string]bool) (string, bool) {
	name := strings.ToLower(rec.name)
	address := rec.Type == "A" || rec.Type == "AAAA"
	top := ""
	for _, cut := range cuts {
		ofCut := name == cut && (rec.Type == "NS" || rec.Type == "DS")
		if atOrBelow(name, cut) && !ofCut && !(address && glue[name]) {
			// named refers from the highest delegation, which has the shortest name.
			if top == "" || len(cut) < len(top) {
				top = cut
			}
		}
	}
	return top, top != ""
}

// hiddenRecords are those that a change hides. What was under a delegation before, like glue
// that no name server needs any more, is no news.
func hiddenRecords(before, after *Zone) []string {
	old := map[string]bool{}
	oldCuts := before.delegations()
	for _, rec := range before.records {
		name := strings.ToLower(rec.name)
		if slices.ContainsFunc(oldCuts, func(cut string) bool { return atOrBelow(name, cut) }) {
			old[rec.content()] = true
		}
	}
	cuts, glue := after.delegations(), nsTargets(after)
	var hidden []string
	for _, rec := range after.records {
		if _, under := hiddenBy(rec, cuts, glue); under && !old[rec.content()] {
			hidden = append(hidden, relative(rec.name, after.name)+" "+rec.Type)
		}
	}
	return sentence("A delegation would hide these records from clients", hidden)
}

// danglingTarget returns the name in the zone that a CNAME record points at although a client
// gets nothing there.
func danglingTarget(rec record, x nameIndex, zone string) (string, bool) {
	if rec.Type != "CNAME" || rec.ReadOnly {
		return "", false
	}
	target := strings.ToLower(rec.Data[0])
	return target, atOrBelow(target, zone) && !x.resolves(target)
}

// danglingCNAMEs are those whose target in this zone the change takes away.
func danglingCNAMEs(before, after *Zone) []string {
	was, is := indexOf(before), indexOf(after)
	var dangling []string
	for _, rec := range after.records {
		if target, dangles := danglingTarget(rec, is, after.name); dangles && was.resolves(target) {
			from, to := relative(rec.name, after.name), relative(target, after.name)
			dangling = append(dangling, from+" CNAME "+to)
		}
	}
	return sentence("These CNAME records would point at nothing", dangling)
}

// Problems says what about each record of the zone breaks a guardrail, by the ID of the record.
// Confirmed changes and edits by hand can leave such records.
func (z *Zone) Problems() map[string]string {
	x, glue := indexOf(z), nsTargets(z)
	problems := map[string]string{}
	for _, rec := range z.records {
		var found []string
		if cut, hidden := hiddenBy(rec, x.cuts, glue); hidden {
			found = append(found, fmt.Sprintf(
				"Hidden: %s is delegated, so named refers clients to other name servers instead.",
				relative(cut, z.name)))
		}
		if target, dangles := danglingTarget(rec, x, z.name); dangles {
			found = append(found, fmt.Sprintf(
				"Points at nothing: the zone has no records for %s.", relative(target, z.name)))
		}
		if len(found) > 0 {
			problems[rec.ID] = strings.Join(found, " ")
		}
	}
	return problems
}

// removedSet is a name and type that a change takes out of the zone.
type removedSet struct {
	name, rrtype string // the name in lower case, with the dot
	ttl          uint32
}

func removedSets(before, after *Zone) []removedSet {
	kept := map[nameType]bool{}
	if after != nil {
		for _, rec := range after.records {
			kept[nameTypeOf(rec)] = true
		}
	}
	var sets []removedSet
	for _, rec := range before.records {
		set := nameTypeOf(rec)
		if rec.Type != "SOA" && !kept[set] {
			kept[set] = true // each set only once
			sets = append(sets, removedSet{set.name, set.rrtype, rec.ttl})
		}
	}
	return sets
}

// queryCheck matches the query log against the sets that a change removes.
type queryCheck struct {
	names nameIndex  // of the zone before the change
	own   netip.Addr // where the queries of Test a record come from
	now   time.Time
}

// isCut reports whether a set is a delegation, which answers for every name below it.
func (c queryCheck) isCut(set removedSet) bool {
	return set.rrtype == "NS" && slices.Contains(c.names.cuts, set.name)
}

// patterns finds the lines of the query log about any of sets, in searches that are not too
// long for journalctl.
func (c queryCheck) patterns(sets []removedSet) []string {
	var patterns, piece []string
	size := 0
	for _, set := range sets {
		alternative := c.pattern(set)
		if size+len(alternative) > maxPattern && len(piece) > 0 {
			patterns = append(patterns, anyOf(piece))
			piece, size = nil, 0
		}
		piece = append(piece, alternative)
		size += len(alternative) + len("|")
	}
	return append(patterns, anyOf(piece))
}

func anyOf(alternatives []string) string {
	return "query: (" + strings.Join(alternatives, "|") + ") "
}

// pattern finds the lines of the query log about a set.
func (c queryCheck) pattern(set removedSet) string {
	name, types := quoted(set.name), "("+set.rrtype+"|ANY)"
	if c.isCut(set) || set.rrtype == "CNAME" {
		types = `\S+` // every query for the name gets the referral or the alias
	}
	switch {
	case c.isCut(set):
		name = `(\S+\.)?` + name
	case strings.HasPrefix(set.name, "*."):
		name = `(\S+\.)?` + quoted(set.name[2:])
	}
	return name + " IN " + types
}

// quoted is a name as the log has it, without the final dot, for a pattern.
func quoted(name string) string {
	return regexp.QuoteMeta(strings.TrimSuffix(name, "."))
}

// concerns reports whether a query is for what this set answers.
func (c queryCheck) concerns(set removedSet, q querylog.Query) bool {
	name := strings.ToLower(q.Name) + "."
	switch {
	case c.isCut(set):
		return atOrBelow(name, set.name)
	case set.rrtype != "CNAME" && q.Type != set.rrtype && q.Type != "ANY":
		return false
	case strings.HasPrefix(set.name, "*."):
		return strings.HasSuffix(name, set.name[1:]) && !c.names.records[name]
	}
	return name == set.name
}

// inUse reports whether a query still counts: from a client, and recent enough that a resolver
// may ask again. The window is that of Route 53.
func (c queryCheck) inUse(set removedSet, q querylog.Query) bool {
	addr, err := netip.ParseAddr(q.Client)
	if err == nil && (addr.Unmap().IsLoopback() || addr.Unmap() == c.own) {
		return false // like Test a record
	}
	window := min(15*time.Minute+time.Duration(set.ttl)*time.Second, time.Hour)
	return c.now.Sub(q.Time) <= window && c.concerns(set, q)
}

// asked describes the sets that have a query that counts, with the newest one.
func (c queryCheck) asked(sets []removedSet, zone string, queries []querylog.Query) []string {
	var asked []string
	for _, set := range sets {
		i := slices.IndexFunc(queries, func(q querylog.Query) bool { return c.inUse(set, q) })
		if i >= 0 {
			q := queries[i]
			asked = append(asked, fmt.Sprintf("%s %s (%s, %s)",
				relative(set.name, zone), set.rrtype, q.Client, ago(c.now.Sub(q.Time))))
		}
	}
	return asked
}

func ago(age time.Duration) string {
	switch minutes := int(age / time.Minute); minutes {
	case 0:
		return "just now"
	case 1:
		return "1 minute ago"
	default:
		return fmt.Sprintf("%d minutes ago", minutes)
	}
}

// stillQueried are the sets that a change removes although clients ask for them, as far as the
// query log tells. Where bindhole cannot read all of that, it says so, for the user to confirm.
func (s *Zones) stillQueried(ctx context.Context, before, after *Zone) []string {
	sets := removedSets(before, after)
	if len(sets) == 0 {
		return nil
	}
	check := queryCheck{indexOf(before), s.Conf.LocalAddress().Addr(), s.time()}
	patterns := []string{`query: (\S+\.)?` + quoted(before.name) + " IN "} // the whole zone goes
	if after != nil {
		patterns = check.patterns(sets)
	}
	queries, complete, err := s.searchQueries(ctx, patterns)
	if err != nil {
		slog.Warn("cannot check the query log", "zone", before.Name(), "error", err)
		return []string{"bindhole cannot read the query log, so it cannot tell whether clients still ask for what would go."}
	}
	asked := check.asked(sets, before.name, queries)
	if len(asked) == 0 && !complete {
		return []string{"The query log has more lines than bindhole reads, so it cannot tell whether clients still ask for what would go."}
	}
	return sentence("Clients still ask for what would go", asked)
}

// searchQueries reads the lines of the last hour that match the patterns, and reports whether
// those are all of them.
func (s *Zones) searchQueries(
	ctx context.Context, patterns []string,
) ([]querylog.Query, bool, error) {
	var queries []querylog.Query
	complete := true
	for _, pattern := range patterns {
		found, err := s.Journal.Recent(ctx, pattern, maxLogMatches)
		if err != nil {
			return nil, false, err
		}
		queries = append(queries, found...)
		complete = complete && len(found) < maxLogMatches
	}
	return queries, complete, nil
}
