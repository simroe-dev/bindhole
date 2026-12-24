// Package share publishes what this server changes to the other servers of its cluster: it
// keeps the cluster state, and what bindhole published last, in a state file. A server without
// a cluster has no such file, and no Share.
package share

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/safefile"
)

const stateFile = "state.json"

// sharedOptions are the options of named that all servers of a cluster have. The others are
// about one machine.
var sharedOptions = []string{
	"allow-query", "allow-recursion", "allow-transfer", "rate-limit", "recursion", "version",
}

// Share is the part of this server in a cluster.
type Share struct {
	path  string
	zones *bind.Zones
	conf  *bind.NamedConf

	mu   sync.Mutex
	kept kept
	node *cluster.Node
}

// kept is the state file.
type kept struct {
	ID        cluster.NodeID       `json:"id"`
	State     cluster.State        `json:"state"`
	Published map[string]published `json:"published"` // zones, by name
	Options   map[string]string    `json:"options"`   // as JSON
	Unshared  map[string]string    `json:"unshared"`  // why a zone is not shared
}

// published is a zone as this server published it last, which changes are compared with.
type published struct {
	Settings settings                       `json:"settings"`
	Sets     map[cluster.Name]cluster.RRSet `json:"sets"`
	Locks    map[cluster.Name]string        `json:"locks"` // comments
}

type settings struct {
	MName      string `json:"mname"`
	RName      string `json:"rname"`
	Refresh    uint32 `json:"refresh"`
	Retry      uint32 `json:"retry"`
	Expire     uint32 `json:"expire"`
	Minimum    uint32 `json:"minimum"`
	DefaultTTL uint32 `json:"default_ttl"`
}

func newShare(dir string, zones *bind.Zones, conf *bind.NamedConf) *Share {
	return &Share{
		path:  filepath.Join(dir, stateFile),
		zones: zones,
		conf:  conf,
		kept: kept{
			Published: map[string]published{},
			Options:   map[string]string{},
			Unshared:  map[string]string{},
		},
	}
}

// Open returns the part of this server in a cluster from the state file in dir, or false if it
// has none.
func Open(dir string, zones *bind.Zones, conf *bind.NamedConf) (*Share, bool, error) {
	s := newShare(dir, zones, conf)
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(data, &s.kept); err != nil {
		return nil, false, fmt.Errorf("read %s: %w", s.path, err)
	}
	s.node = cluster.LoadNode(s.kept.ID, s.kept.State, time.Now)
	return s, true, nil
}

// Create starts a cluster of this server alone, in dir, and publishes all that it has.
func Create(
	ctx context.Context, dir string, zones *bind.Zones, conf *bind.NamedConf,
) (*Share, error) {
	s := newShare(dir, zones, conf)
	s.kept.ID = cluster.NodeID(rand.Text())
	s.node = cluster.NewNode(s.kept.ID, time.Now)
	defaults, err := zones.Defaults()
	if err != nil {
		return nil, err
	}
	s.node.SetGlobal("defaults", defaults)
	if err := s.Applied(ctx, bind.NeedsReload, time.Now()); err != nil {
		return nil, err
	}
	return s, nil
}

// Applied publishes what named uses since it did done, which began at start: after a reload,
// all of it, and after a reconfig, the zones that came or went and the options.
func (s *Share) Applied(ctx context.Context, done bind.Need, start time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := errors.Join(s.publishZones(done, start), s.publishOptions(ctx))
	return errors.Join(err, s.save())
}

// Locks publishes the locks of a zone, which the other servers have to keep at once.
func (s *Share) Locks(zone string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	z, err := s.zones.Get(zone)
	if err != nil {
		return err
	}
	return errors.Join(s.publishLocks(z), s.save())
}

// Defaults publishes what new zones get, at once.
func (s *Share) Defaults(d bind.ZoneDefaults) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.node.SetGlobal("defaults", d)
	return s.save()
}

// Password publishes a password of the web UI, at once. An empty hash removes it.
func (s *Share) Password(role auth.Role, hash auth.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.node.SetGlobal("password "+string(role), hash.String())
	return s.save()
}

func (s *Share) publishZones(done bind.Need, start time.Time) error {
	names, err := s.zones.List()
	if err != nil {
		return err
	}
	var failed []error
	for _, name := range names {
		failed = append(failed, s.publishZone(name, done, start))
	}
	s.forget(names)
	return errors.Join(failed...)
}

// publishZone publishes one zone, or notes why it is not shared.
func (s *Share) publishZone(name string, done bind.Need, start time.Time) error {
	old, known := s.kept.Published[name]
	// After a reconfig, named has not read the file of a zone that it had.
	readAgain := !known || done != bind.NeedsReconfig
	info, err := os.Stat(s.zones.File(name))
	if err == nil && readAgain && info.ModTime().After(start) {
		return nil // named may not have read this yet: the next apply takes it
	}
	z, err := s.zones.Get(name)
	if refused, ok := errors.AsType[*bind.Error](err); ok {
		s.kept.Unshared[name] = refused.Message
		return nil
	}
	if err != nil {
		return err
	}
	if !readAgain {
		return s.publishLocks(z)
	}
	now, reason, ok := read(z)
	if !ok {
		s.kept.Unshared[name] = reason // the other servers keep what they have
		return nil
	}
	delete(s.kept.Unshared, name)
	if known {
		s.publishChanges(name, old, now)
	} else {
		s.node.CreateZone(name, 0, now.Settings, now.Sets)
	}
	now.Locks = old.Locks
	s.kept.Published[name] = now
	s.node.RaiseSerial(name, z.SOA().Serial)
	return s.publishLocks(z)
}

func (s *Share) publishChanges(zone string, old, now published) {
	changed := map[cluster.Name]cluster.RRSet{}
	for name, set := range now.Sets {
		if !reflect.DeepEqual(old.Sets[name], set) {
			changed[name] = set
		}
	}
	for name := range old.Sets {
		if _, ok := now.Sets[name]; !ok {
			changed[name] = cluster.RRSet{}
		}
	}
	s.node.SetSets(zone, changed)
	if now.Settings != old.Settings {
		s.node.SetSettings(zone, now.Settings)
	}
}

// forget deletes the published zones that are gone.
func (s *Share) forget(names []string) {
	gone := func(name string) bool { return !slices.Contains(names, name) }
	for _, name := range slices.Sorted(maps.Keys(s.kept.Published)) {
		if gone(name) {
			s.node.DeleteZone(name)
			delete(s.kept.Published, name)
		}
	}
	maps.DeleteFunc(s.kept.Unshared, func(name, _ string) bool { return gone(name) })
}

// publishLocks publishes the locks of a published zone. Those of a new zone go with it.
func (s *Share) publishLocks(z *bind.Zone) error {
	zone, known := s.kept.Published[z.Name()]
	if !known {
		return nil
	}
	locks, err := s.zones.RecordLocks(z)
	if err != nil {
		return err
	}
	now := map[cluster.Name]string{}
	for _, l := range locks {
		now[cluster.Name{Owner: strings.ToLower(l.Name), Type: l.Type}] = l.Comment
	}
	for name, comment := range now {
		if old, ok := zone.Locks[name]; !ok || old != comment {
			s.node.Lock(z.Name(), name, comment)
		}
	}
	for name := range zone.Locks {
		if _, ok := now[name]; !ok {
			s.node.Unlock(z.Name(), name)
		}
	}
	zone.Locks = now
	s.kept.Published[z.Name()] = zone
	return nil
}

func (s *Share) publishOptions(ctx context.Context) error {
	options, err := s.conf.Options(ctx)
	if err != nil {
		return err
	}
	for _, name := range sharedOptions {
		// One that bindhole cannot edit here stays as each server has it.
		if _, ok := options.ReadOnly[name]; ok {
			continue
		}
		data, err := json.Marshal(options.Values[name])
		if err != nil {
			return fmt.Errorf("publish the option %s: %w", name, err)
		}
		if s.kept.Options[name] != string(data) {
			s.node.SetGlobal("option "+name, json.RawMessage(data))
			s.kept.Options[name] = string(data)
		}
	}
	return nil
}

// read returns a zone as it can be shared, or why it cannot be.
func read(z *bind.Zone) (published, string, bool) {
	soa := z.SOA()
	zone := published{
		Settings: settings{MName: soa.MName, RName: soa.RName, Refresh: soa.Refresh,
			Retry: soa.Retry, Expire: soa.Expire, Minimum: soa.Minimum, DefaultTTL: z.DefaultTTL()},
		Sets: map[cluster.Name]cluster.RRSet{},
	}
	for _, r := range z.Records("", "") {
		if r.ReadOnly {
			return published{}, fmt.Sprintf("bindhole cannot write its %s record of %s.",
				r.Type, r.Name), false
		}
		name := cluster.Name{Owner: strings.ToLower(r.Name), Type: r.Type}
		set := zone.Sets[name]
		set.Data = append(set.Data, r.Data)
		if r.TTL != nil {
			set.TTL = r.TTL
		}
		zone.Sets[name] = set
	}
	for _, set := range zone.Sets {
		slices.SortFunc(set.Data, slices.Compare[[]string])
	}
	return zone, "", true
}

// save writes the state file, which holds password hashes, so only root may read it.
func (s *Share) save() error {
	s.kept.State = s.node.State
	data, err := json.Marshal(s.kept) // not indented, as that would change the values
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	return safefile.Replace(s.path, string(data)+"\n", safefile.Private)
}
