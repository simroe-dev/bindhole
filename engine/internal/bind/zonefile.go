package bind

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Zones is the directory with the zone files that bindhole manages. The file of
// the zone example.com is example.com.zone. All other files are left alone.
type Zones struct {
	Dir       string
	StateDir  StateDir
	Checkzone Checkzone
	Conf      *NamedConf // gets a statement for each new zone
	Serial    string     // SerialDate or SerialIncrement

	now func() time.Time // for the tests
}

// How to find the next serial of a zone.
const (
	SerialDate      = "date"      // 2026121500, 2026121501, ... on 15 December 2026
	SerialIncrement = "increment" // 1, 2, ...
)

const zoneSuffix = ".zone"

var zoneForm = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)*$`)

// zoneName checks the name of a zone and returns it in lower case and without a
// dot at the end. The result is safe as part of a file name.
func zoneName(name string) (string, error) {
	zone := strings.ToLower(strings.TrimSuffix(name, "."))
	if !zoneForm.MatchString(zone) {
		return "", refuse(InvalidZone, "%q is not a valid name for a zone. Write other letters than a to z in Punycode (xn--...).", name)
	}
	if len(zone) > 200 { // file names have a limit, too
		return "", refuse(InvalidZone, "The name of the zone is too long.")
	}
	return zone, nil
}

// File returns the path of the file of a zone.
func (s *Zones) File(zone string) string { return filepath.Join(s.Dir, zone+zoneSuffix) }

// List returns the names of all zones.
func (s *Zones) List() ([]string, error) {
	files, err := os.ReadDir(s.Dir) // sorted by name
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var names []string
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), zoneSuffix)
		if zone, err := zoneName(name); ok && err == nil && zone == name && !f.IsDir() {
			names = append(names, name)
		}
	}
	return names, nil
}

// Get reads a zone.
func (s *Zones) Get(name string) (*Zone, error) {
	_, z, err := s.load(name)
	return z, err
}

// Notes returns what is wrong with a zone: what named-checkzone has to say about
// its file, and whether named.conf has a statement for it.
func (s *Zones) Notes(ctx context.Context, z *Zone) []string {
	path := s.File(z.Name())
	notes, err := s.Checkzone.Check(ctx, z.Name(), path)
	if err != nil && notes == nil {
		notes = []string{err.Error()}
	}
	return append(notes, s.Conf.zoneNotes(ctx, z.Name(), path)...)
}

func (s *Zones) load(name string) (file, *Zone, error) {
	notFound := refuse(ZoneNotFound, "There is no zone %q.", name)
	zone, err := zoneName(name)
	if err != nil {
		return file{}, nil, notFound
	}
	f, err := readFile(s.File(zone))
	if errors.Is(err, fs.ErrNotExist) {
		return file{}, nil, notFound
	}
	if err != nil {
		return file{}, nil, err
	}
	if err := checkJournal(s.File(zone), f.path); err != nil {
		return file{}, nil, err
	}
	z, err := parseZone(zone+".", f.text)
	if refused, ok := errors.AsType[*Error](err); ok {
		return file{}, nil, refuse(refused.Key, "bindhole cannot edit %s: %s.", s.File(zone), refused.Message)
	}
	return f, z, err
}

// checkJournal refuses zone files for which named has a journal. That is the case
// if named changes the zone itself, signs it, or compares its versions. When such
// a file changes and named restarts before a reload, it does not load the zone
// any more.
func checkJournal(paths ...string) error {
	for _, path := range paths {
		_, err := os.Lstat(path + ".jnl")
		if err == nil {
			return refuse(ZoneUnsupported, "bindhole cannot edit %s: named has a journal for this zone, %s.jnl, "+
				"and might not load it any more after a change by someone else.", path, path)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("look for a journal of %s: %w", path, err)
		}
	}
	return nil
}

// Create makes a new zone, with a statement in named.conf. Its records have to
// include an NS record for the zone itself, and the address of a name server that
// is in the zone. If the SOA has no names, they get a default.
func (s *Zones) Create(ctx context.Context, name string, soa SOA, defaultTTL uint32, records []Record) (*Zone, error) {
	zone, err := zoneName(name)
	if err != nil {
		return nil, err
	}
	z, err := newZone(zone+".", soa, defaultTTL, records)
	if err != nil {
		return nil, err
	}
	if err := z.setSerial(s.nextSerial(0)); err != nil {
		return nil, err
	}
	if err := s.createZone(ctx, zone, z); err != nil {
		return nil, err
	}
	return z, nil
}

// createZone writes the file of a zone that has none, and its statement in named.conf.
func (s *Zones) createZone(ctx context.Context, zone string, z *Zone) error {
	unlock, err := s.StateDir.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	exists := refuse(ZoneExists, "There is already a zone %q.", zone)
	if _, err := os.Lstat(s.File(zone)); err == nil {
		return exists
	}
	if err := checkJournal(s.File(zone)); err != nil { // of an earlier zone
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	tmp, err := s.writeChecked(ctx, zone, s.Dir, z)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	statement, err := s.Conf.addZone(ctx, zone, s.File(zone))
	if err != nil {
		return err
	}
	defer statement.discard()
	if err := create(tmp, s.File(zone)); errors.Is(err, fs.ErrExist) {
		return exists
	} else if err != nil {
		return err
	}
	return commitNewZone(statement.commit, s.File(zone))
}

// commitNewZone adds the statement of a new zone, and removes the file of the
// zone again if that fails.
func commitNewZone(commit func() error, file string) error {
	err := commit()
	if err == nil {
		return nil
	}
	if left := os.Remove(file); left != nil {
		// %v, not %w: the API does not log an error that wraps a refusal.
		return fmt.Errorf("%v; cannot remove the new zone file: %w", err, left)
	}
	return err
}

// newZone returns a zone in the layout that most people use for a zone file.
func newZone(name string, soa SOA, defaultTTL uint32, records []Record) (*Zone, error) {
	z, err := parseZone(name, "; Zone file of "+name+" Created by bindhole.\n"+
		"$TTL 0\n"+
		"@\tIN\tSOA\t. . (\n"+
		"\t\t0          ; serial\n"+
		"\t\t0          ; refresh\n"+
		"\t\t0          ; retry\n"+
		"\t\t0          ; expire\n"+
		"\t\t0          ; minimum\n"+
		"\t\t)\n")
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		if _, err := z.Add(r); err != nil {
			return nil, err
		}
	}
	ns := z.Records("@", "NS")
	if len(ns) == 0 {
		return nil, refuse(InvalidZone, "The zone needs an NS record for its own name, which is @.")
	}
	if soa.MName == "" {
		soa.MName = ns[0].Data[0]
	}
	// But nobody reads mail for hostmaster.2.0.192.in-addr.arpa.
	if soa.RName == "" && !strings.HasSuffix(name, ".arpa.") {
		soa.RName = "hostmaster"
	}
	if err := z.SetSOA(soa, defaultTTL); err != nil {
		return nil, err
	}
	return z, nil
}

// Update changes a zone. If the change does not fail, the zone gets a new
// serial, and its file is replaced after named-checkzone has accepted it.
func (s *Zones) Update(ctx context.Context, name string, change func(*Zone) error) (*Zone, error) {
	unlock, err := s.StateDir.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	old, z, err := s.load(name)
	if err != nil {
		return nil, err
	}
	if err := change(z); err != nil {
		return nil, err
	}
	if join(z.entries) == old.text {
		return z, nil
	}
	if err := z.setSerial(s.nextSerial(z.SOA().Serial)); err != nil {
		return nil, err
	}
	tmp, err := s.writeChecked(ctx, z.Name(), filepath.Dir(old.path), z)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp) // it is gone already if all goes well
	if err := s.StateDir.replace(z.Name(), old, tmp); err != nil {
		return nil, err
	}
	return z, nil
}

// Delete removes a zone from named.conf, and then its file. It returns what was in
// the file, which also stays in the backups.
func (s *Zones) Delete(ctx context.Context, name string) (*Zone, error) {
	unlock, err := s.StateDir.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	old, z, err := s.load(name)
	if err != nil {
		return nil, err
	}
	statement, err := s.Conf.removeZone(ctx, z.Name())
	if err != nil {
		return nil, err
	}
	defer statement.discard()
	if err := s.StateDir.backup(z.Name(), old); err != nil {
		return nil, err
	}
	if err := statement.commit(); err != nil {
		return nil, err
	}
	if err := os.Remove(s.File(z.Name())); err != nil {
		return nil, err
	}
	return z, nil
}

// writeChecked puts the content of a zone into a temporary file, next to where
// it has to go, and lets named-checkzone check it. The caller has to rename or
// remove the file.
func (s *Zones) writeChecked(ctx context.Context, zone, dir string, z *Zone) (path string, err error) {
	tmp, err := writeTemp(dir, join(z.entries))
	if err != nil {
		return "", err
	}
	if _, err := s.Checkzone.Check(ctx, zone, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

func (s *Zones) time() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// nextSerial returns a serial that other name servers take for newer than the
// old one. Serials go round in a circle, so "newer" is at most half of it ahead
// (RFC 1982).
func (s *Zones) nextSerial(old uint32) uint32 {
	if s.Serial == SerialDate {
		y, m, d := s.time().Date()
		if today := uint32(y*1000000 + int(m)*10000 + d*100); int32(today-old) > 0 {
			return today
		}
	}
	return max(old+1, 1)
}

func (z *Zone) setSerial(serial uint32) error {
	soa := z.SOA()
	soa.Serial = serial
	return z.SetSOA(soa, z.defaultTTL)
}
