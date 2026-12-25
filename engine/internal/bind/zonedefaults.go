package bind

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/statedir"
)

// ZoneDefaults are what a new zone gets where the request for it says nothing.
type ZoneDefaults struct {
	NameServers []string `json:"name_servers"` // full names, like ns1.example.com.
	RName       string   `json:"rname"`        // the admin's mail address as a name, or ""
	DefaultTTL  uint32   `json:"default_ttl"`
	Refresh     uint32   `json:"refresh"`
	Retry       uint32   `json:"retry"`
	Expire      uint32   `json:"expire"`
	Minimum     uint32   `json:"minimum"`
}

// Not defaults.json, which notes what bindhole added to named.conf.
func (s *Zones) zoneDefaultsPath() string {
	return filepath.Join(s.StateDir.Path, "zone-defaults.json")
}

// Defaults returns the defaults for new zones. Until someone sets them, the times follow the
// advice of RFC 1912 and, for the minimum, RFC 2308.
func (s *Zones) Defaults() (ZoneDefaults, error) {
	d := ZoneDefaults{
		DefaultTTL: 3600,
		Refresh:    14400,
		Retry:      3600,
		Expire:     1209600,
		Minimum:    3600,
	}
	path := s.zoneDefaultsPath()
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &d)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ZoneDefaults{}, fmt.Errorf("read %s: %w", path, err)
	}
	if d.NameServers == nil {
		d.NameServers = []string{} // for the API
	}
	return d, nil
}

// SetDefaults keeps the defaults, and refuses what would stop every new zone later.
func (s *Zones) SetDefaults(d ZoneDefaults) error {
	if err := d.check(); err != nil {
		return err
	}
	return statedir.WriteJSON(s.zoneDefaultsPath(), d)
}

// check builds a zone with the defaults, so that a bad value shows now.
func (d ZoneDefaults) check() error {
	for i, name := range d.NameServers {
		if name == "." || !strings.HasSuffix(name, ".") {
			return refusal.New(refusal.InvalidZone, "Write the full name of %s, with a dot at the end.", name)
		}
		same := func(other string) bool { return strings.EqualFold(other, name) }
		if slices.ContainsFunc(d.NameServers[:i], same) {
			return refusal.New(refusal.InvalidZone, "The name server %s is there twice.", name)
		}
	}
	if d.RName != "" && !strings.HasSuffix(d.RName, ".") {
		return refusal.New(refusal.InvalidZone, "Write the mail address as a full name, like hostmaster.example.com.")
	}
	names := d.NameServers
	if len(names) == 0 {
		names = []string{"ns.invalid."} // a zone needs one
	}
	_, err := newZone("bindhole.invalid.", d.SOA(), d.DefaultTTL, nameServerRecords(names))
	return err
}

// SOA is the part of the SOA record that the defaults have. newZone chooses the rest.
func (d ZoneDefaults) SOA() SOA {
	return SOA{
		RName:   d.RName,
		Refresh: d.Refresh,
		Retry:   d.Retry,
		Expire:  d.Expire,
		Minimum: d.Minimum,
	}
}

// WithNameServers adds the default name servers to the records of a new zone, unless they
// name the servers of the zone already.
func (d ZoneDefaults) WithNameServers(zone string, records []Record) []Record {
	full := strings.TrimSuffix(zone, ".") + "."
	named := slices.ContainsFunc(records, func(r Record) bool {
		return strings.EqualFold(r.Type, "NS") && (r.Name == "@" || strings.EqualFold(r.Name, full))
	})
	if named {
		return records
	}
	return append(nameServerRecords(d.NameServers), records...)
}

func nameServerRecords(names []string) []Record {
	var records []Record
	for _, name := range names {
		records = append(records, Record{Name: "@", Type: "NS", Data: []string{name}})
	}
	return records
}
