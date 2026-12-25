package bind

import (
	"context"
	"errors"
	"strings"

	"bindhole/engine/internal/refusal"
)

// Import makes a new zone from the text of a zone file, such as one of another
// server. It writes the file anew from the records, so that BIND never reads the
// upload, which could make it include any file of the server.
func (s *Zones) Import(ctx context.Context, name, text string) (*Zone, error) {
	zone, err := zoneName(name)
	if err != nil {
		return nil, err
	}
	source, err := parseZone(zone+".", text)
	if err != nil {
		return nil, importError(err)
	}
	z, err := rebuild(source)
	if err != nil {
		return nil, importError(err)
	}
	if err := s.checkGuardrails(ctx, &Zone{name: z.name}, z); err != nil {
		return nil, err
	}
	// Past the serial of the file too: secondaries may have that one.
	if err := s.createZone(ctx, zone, z, s.after(zone, source.SOA().Serial)); err != nil {
		return nil, err
	}
	return z, nil
}

// Export returns the name of a zone and the text of its file, with comments.
func (s *Zones) Export(name string) (zone, text string, err error) {
	f, z, err := s.load(name)
	if err != nil {
		return "", "", err
	}
	return z.Name(), f.Text, nil
}

// importError blames what stops an import on the upload, not on a zone here.
func importError(err error) error {
	if refused, ok := errors.AsType[*refusal.Error](err); ok {
		reason := strings.TrimSuffix(refused.Message, ".")
		return refusal.New(refusal.InvalidZone, "Cannot import the file: %s.", reason)
	}
	return err
}

// rebuild returns a zone with the settings and records of source, holding
// nothing that bindhole would not write itself.
func rebuild(source *Zone) (*Zone, error) {
	z, err := blankZone(source.name)
	if err != nil {
		return nil, err
	}
	if err := z.SetSOA(source.SOA(), source.defaultTTL); err != nil {
		return nil, err
	}
	records, err := z.accept(source)
	if err != nil {
		return nil, err
	}
	if err := z.appendAll(records); err != nil {
		return nil, err
	}
	if len(z.Records("@", "NS")) == 0 {
		return nil, refusal.New(refusal.InvalidZone, "The zone needs an NS record for its own name, which is @.")
	}
	return z, nil
}

// accept checks the records of source like new ones for z, and drops doubles,
// as BIND does.
func (z *Zone) accept(source *Zone) ([]record, error) {
	var list []record
	seen := map[string]bool{}
	ttls := map[string]uint32{} // BIND serves a name and type with one TTL
	for _, rec := range source.records {
		if rec.Type == "SOA" {
			continue
		}
		line := source.entries[rec.entry].line
		if rec.ReadOnly {
			return nil, refusal.New(refusal.InvalidZone, "line %d: bindhole cannot write this %s record", line, rec.Type)
		}
		next, err := z.check(rec.Record, record{})
		if err != nil {
			return nil, refusal.New(refusal.InvalidZone, "line %d: %v", line, err)
		}
		set := strings.ToLower(next.name) + " " + next.Type
		if ttl, ok := ttls[set]; ok && ttl != next.ttl {
			return nil, refusal.New(refusal.InvalidZone, "line %d: %s %s has the TTLs %d and %d, but needs one",
				line, rec.Name, rec.Type, ttl, next.ttl)
		}
		ttls[set] = next.ttl
		if content := next.content(); !seen[content] {
			seen[content] = true
			list = append(list, next)
		}
	}
	return list, nil
}

// appendAll writes all records in one step: Add reads the whole file each time,
// which takes too long for thousands of records.
func (z *Zone) appendAll(records []record) error {
	soa := z.records[z.soa()]
	ed := z.begin()
	for _, rec := range records {
		ed.entries = append(ed.entries, z.newEntry(soa, rec))
		ed.records = append(ed.records, rec)
	}
	return z.finish(ed)
}
