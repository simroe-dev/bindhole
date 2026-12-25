// Package share is the part of this server in a cluster. It publishes what this server changes
// into the shared state, writes into the files what other servers change, and exchanges the
// state with them in sealed messages. A server without a cluster has no state file, and
// publishes nothing.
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
	"sync/atomic"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/courier"
	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/safefile"
	"bindhole/engine/internal/seal"
	"bindhole/engine/internal/statedir"
)

const stateFile = "state.json"

// The keys of the values in the global state.
const (
	passwordKey = "password " // and the role
	optionKey   = "option "   // and the name
	defaultsKey = "defaults"
)

// sharedOptions are the options of named that all servers of a cluster have. The others are
// about one machine.
var sharedOptions = []string{
	"allow-query", "allow-recursion", "allow-transfer", "rate-limit", "recursion", "version",
}

// Named makes named use what other servers have changed.
type Named interface {
	Reconfig(context.Context) error
	ReloadZone(context.Context, string) error
	Status(context.Context) (program.Status, error)
}

// Courier sends a request to another server, and returns what it answers.
type Courier interface {
	Do(context.Context, courier.Request) ([]byte, error)
}

// Logins are the web passwords, which the servers of a cluster share. The share asks for them
// with its own lock held, so nothing may call the share while it holds theirs.
type Logins interface {
	Password(auth.Role) auth.Hash
	SetPassword(context.Context, auth.Role, auth.Hash) error
}

// Config is what a Share needs of the rest of the worker.
type Config struct {
	Dir     string // of the state file
	Zones   *bind.Zones
	Conf    *namedconf.Conf
	Pending *statedir.Pending // changes of this server that named does not use yet
	Named   Named
	Dig     program.Dig // checks that named serves what has arrived, if it has a path
	Courier Courier
	Cert    func() ([]byte, error) // the TLS certificate, DER; nil without TLS
	Name    string                 // of this server, for people
	Port    uint16                 // of the web UI with TLS
}

// Share is the part of this server in a cluster.
type Share struct {
	Config
	logins Logins
	kick   chan struct{} // there may be something to send or apply

	// waitingNow is what waiting was after the last apply, for those who cannot wait for mu.
	waitingNow atomic.Pointer[[]string]

	mu       sync.Mutex
	node     *cluster.Node // nil without a cluster
	kept     kept
	peers    map[cluster.NodeID]*peer
	waiting  map[string]bool   // zones and options that wait for an apply here
	problems map[string]string // why zones and options do not follow the cluster
}

// kept is the state file.
type kept struct {
	Version   int                   `json:"version"` // the protocol that wrote the file
	ID        cluster.NodeID        `json:"id"`
	Keys      seal.Keys             `json:"keys"`
	State     cluster.State         `json:"state"`
	Published map[string]published  `json:"published"` // the zones with files, by name
	Seen      map[string]cluster.VV `json:"seen"`      // of each zone, as far as files show it
	Options   map[string]option     `json:"options"`
	Passwords map[auth.Role]string  `json:"passwords"` // as published or applied last
	Defaults  string                `json:"defaults"`  // the same
	Unshared  map[string]string     `json:"unshared"`  // why a zone is not shared
	Invites   map[string]time.Time  `json:"invites"`   // until when, by the hash of the token
	// What named still has to read of what has been written, kept so that a stop of the
	// worker or a failure of rndc forgets nothing.
	Reconfig bool            `json:"reconfig,omitempty"`
	Reload   map[string]bool `json:"reload,omitempty"` // zones
}

// published is a zone as this server published or wrote it last, which changes are compared
// with.
type published struct {
	Serial   uint32                         `json:"serial"`
	Settings settings                       `json:"settings"`
	Sets     map[cluster.Name]cluster.RRSet `json:"sets"`
	Locks    map[cluster.Name]string        `json:"locks"` // comments
	Read     time.Time                      `json:"read"`  // when the file held this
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

// option is a shared option as the cluster had it last, and as named.conf had it then. JSON.
type option struct {
	Cluster string `json:"cluster"`
	Local   string `json:"local"`
}

func newKept() kept {
	return kept{
		Published: map[string]published{},
		Seen:      map[string]cluster.VV{},
		Options:   map[string]option{},
		Passwords: map[auth.Role]string{},
		Unshared:  map[string]string{},
		Invites:   map[string]time.Time{},
		Reload:    map[string]bool{},
	}
}

// New returns the part of this server in a cluster, with the state of its file if it has one.
func New(cfg Config) (*Share, error) {
	s := &Share{
		Config:   cfg,
		kick:     make(chan struct{}, 1),
		kept:     newKept(),
		peers:    map[cluster.NodeID]*peer{},
		waiting:  map[string]bool{},
		problems: map[string]string{},
	}
	data, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.kept); err != nil {
		return nil, fmt.Errorf("read %s: %w", s.path(), err)
	}
	if s.kept.Version > protocol {
		return nil, fmt.Errorf("%s is of a newer bindhole: update this one", s.path())
	}
	if s.kept.Reload == nil {
		s.kept.Reload = map[string]bool{} // left out of the file when empty
	}
	s.node = cluster.LoadNode(s.kept.ID, s.kept.State, time.Now)
	return s, nil
}

// Attach gives the web passwords. It has to come before the first request.
func (s *Share) Attach(logins Logins) { s.logins = logins }

// InCluster reports whether this server is in a cluster.
func (s *Share) InCluster() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.node != nil
}

func (s *Share) path() string { return filepath.Join(s.Dir, stateFile) }

// save writes the state file, which has keys and password hashes, so only root may read it.
func (s *Share) save() error {
	s.kept.Version, s.kept.State = protocol, s.node.State
	data, err := json.Marshal(s.kept) // not indented, as that would change the values
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return safefile.Replace(s.path(), string(data)+"\n", safefile.Private)
}

// start makes this server a cluster of its own, and publishes all that it has.
func (s *Share) start(ctx context.Context) error {
	hashes := s.hashes() // before the lock: whoever sets a password holds the logins
	keys, err := seal.NewKeys()
	if err != nil {
		return err
	}
	defaults, err := s.Zones.Defaults()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node != nil {
		return nil
	}
	s.kept = newKept()
	s.kept.ID, s.kept.Keys = cluster.NodeID(rand.Text()), keys
	s.node = cluster.NewNode(s.kept.ID, time.Now)
	for role, hash := range hashes {
		s.publishPassword(role, hash)
	}
	s.publishDefaults(defaults)
	err = errors.Join(s.publishZones(statedir.NeedsReload, time.Now()), s.publishOptions(ctx))
	if err != nil {
		s.node = nil
		return err
	}
	return s.save()
}

// hashes returns the web passwords that are set.
func (s *Share) hashes() map[auth.Role]auth.Hash {
	hashes := map[auth.Role]auth.Hash{}
	if s.logins == nil {
		return hashes
	}
	// Without a viewer password, the other servers remove theirs.
	hashes[auth.Viewer] = s.logins.Password(auth.Viewer)
	if admin := s.logins.Password(auth.Admin); admin.IsSet() {
		hashes[auth.Admin] = admin
	}
	return hashes
}

// Applied publishes what named uses since it did done, which began at start: after a reload,
// all of it, and after a reconfig, the zones that came or went and the options. What other
// servers have changed may have waited for this: publishing wakes Run, which applies it.
func (s *Share) Applied(ctx context.Context, done statedir.Need, start time.Time) error {
	return s.publish(func() error {
		return errors.Join(s.publishZones(done, start), s.publishOptions(ctx))
	})
}

// Locks publishes the locks of a zone, which the other servers have to keep at once.
func (s *Share) Locks(zone string) error {
	z, err := s.Zones.Get(zone)
	if err != nil {
		return err
	}
	return s.publish(func() error { return s.publishLocks(z) })
}

// Defaults publishes what new zones get, at once.
func (s *Share) Defaults(d bind.ZoneDefaults) error {
	return s.publish(func() error {
		s.publishDefaults(d)
		return nil
	})
}

// Password publishes the password that the web UI has for role now, at once, also if it has
// none any more. It reads it here, so that two changes at once end up alike everywhere.
func (s *Share) Password(role auth.Role) error {
	return s.publish(func() error {
		s.publishPassword(role, s.logins.Password(role))
		return nil
	})
}

// publish makes a change of the state, if there is a cluster, and has it sent.
func (s *Share) publish(change func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node == nil {
		return nil
	}
	err := errors.Join(change(), s.save())
	s.wake()
	return err
}

// Waiting returns the zones and options that have changes of other servers, which wait for an
// apply here.
func (s *Share) Waiting() []string {
	if list := s.waitingNow.Load(); list != nil {
		return *list
	}
	return nil
}

// showWaiting notes for Waiting what waits now. The caller holds mu.
func (s *Share) showWaiting() {
	list := slices.Sorted(maps.Keys(s.waiting))
	s.waitingNow.Store(&list)
}

// wake has Run send and apply what is new.
func (s *Share) wake() {
	select {
	case s.kick <- struct{}{}:
	default: // it is woken already
	}
}

func (s *Share) publishDefaults(d bind.ZoneDefaults) {
	s.node.SetGlobal(defaultsKey, d)
	s.kept.Defaults = string(s.node.State.Global.Registers[defaultsKey].Value)
}

func (s *Share) publishPassword(role auth.Role, hash auth.Hash) {
	s.node.SetGlobal(passwordKey+string(role), hash.String())
	s.kept.Passwords[role] = hash.String()
}

func (s *Share) publishZones(done statedir.Need, start time.Time) error {
	names, err := s.Zones.List()
	if err != nil {
		return err
	}
	var failed []error
	for _, name := range names {
		failed = append(failed, s.publishZone(name, done, start))
	}
	failed = append(failed, s.forget(names))
	return errors.Join(failed...)
}

// publishZone publishes one zone, or notes why it is not shared.
func (s *Share) publishZone(name string, done statedir.Need, start time.Time) error {
	old, known := s.kept.Published[name]
	// After a reconfig, named has not read the file of a zone that it had.
	readAgain := !known || done != statedir.NeedsReconfig
	info, err := os.Stat(s.Zones.File(name))
	if err == nil && readAgain && info.ModTime().After(start) {
		return nil // named may not have read this yet: the next apply takes it
	}
	z, err := s.Zones.Get(name)
	if refused, ok := errors.AsType[*refusal.Error](err); ok {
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
	var relock []cluster.Name
	if known {
		relock = s.publishChanges(name, old, now)
	} else {
		s.publishNew(name, now)
	}
	now.Locks = old.Locks
	s.kept.Published[name] = now
	s.node.RaiseSerial(name, now.Serial)
	s.lockAgain(name, relock)
	return s.publishLocks(z)
}

// publishNew writes a zone that this server has not published before.
func (s *Share) publishNew(name string, now published) {
	s.node.At(name, s.kept.Seen[name]).Create(0, now.Settings, now.Sets)
	s.seeOwn(name)
}

// publishChanges writes what has changed in a zone, as someone who has seen what its file
// showed, and returns the locked names whose records have changed.
func (s *Share) publishChanges(name string, old, now published) []cluster.Name {
	writer := s.node.At(name, s.kept.Seen[name])
	defer s.seeOwn(name)
	changed := differing(old.Sets, now.Sets)
	writer.SetSets(changed)
	if now.Settings != old.Settings {
		writer.SetSettings(now.Settings)
	}
	return slices.DeleteFunc(slices.Collect(maps.Keys(changed)), func(n cluster.Name) bool {
		_, locked := old.Locks[n]
		return !locked
	})
}

// differing returns the sets of now that old does not have, and empty ones for those that now
// lacks.
func differing(old, now map[cluster.Name]cluster.RRSet) map[cluster.Name]cluster.RRSet {
	changed := map[cluster.Name]cluster.RRSet{}
	for name, set := range now {
		if !reflect.DeepEqual(old[name], set) {
			changed[name] = set
		}
	}
	for name := range old {
		if _, ok := now[name]; !ok {
			changed[name] = cluster.RRSet{}
		}
	}
	return changed
}

// seeOwn notes that the files show the writes of this server.
func (s *Share) seeOwn(zone string) {
	if space, ok := s.node.State.Zones[zone]; ok {
		s.kept.Seen[zone] = s.kept.Seen[zone].Join(cluster.VV{s.kept.ID: space.VV[s.kept.ID]})
	}
}

// fileGone says why a published zone without a file is neither shared nor deleted.
const fileGone = "The zone file is gone, but bindhole has not deleted the zone, so the other servers keep it. Put the file back; to delete the zone everywhere, then delete it with bindhole."

// forget deletes the published zones that bindhole has deleted here. names are the zones with
// a file.
func (s *Share) forget(names []string) error {
	here := func(name string) bool { return slices.Contains(names, name) }
	var failed []error
	for _, name := range slices.Sorted(maps.Keys(s.kept.Published)) {
		if !here(name) {
			failed = append(failed, s.forgetGone(name))
		}
	}
	maps.DeleteFunc(s.kept.Unshared, func(name, reason string) bool {
		if here(name) {
			return reason == fileGone // it is back
		}
		_, published := s.kept.Published[name]
		return !published
	})
	return errors.Join(failed...)
}

// forgetGone deletes a zone without a file, but only if bindhole has deleted it. A file can
// also go with a disk that is not mounted, which must not reach the other servers.
func (s *Share) forgetGone(name string) error {
	deleted, err := s.Zones.DeletedSince(name, s.kept.Published[name].Read)
	if err != nil {
		return err
	}
	if !deleted {
		s.kept.Unshared[name] = fileGone
		return nil
	}
	s.node.At(name, s.kept.Seen[name]).Delete()
	s.seeOwn(name)
	delete(s.kept.Published, name)
	return nil
}

// publishLocks publishes the locks of a published zone. Those of a new zone go with it.
func (s *Share) publishLocks(z *bind.Zone) error {
	zone, known := s.kept.Published[z.Name()]
	if !known {
		return nil
	}
	locks, err := s.Zones.RecordLocks(z)
	if err != nil {
		return err
	}
	now := map[cluster.Name]string{}
	for _, l := range locks {
		now[cluster.Name{Owner: strings.ToLower(l.Name), Type: l.Type}] = l.Comment
	}
	writer := s.node.At(z.Name(), s.kept.Seen[z.Name()])
	for name, comment := range now {
		if old, ok := zone.Locks[name]; !ok || old != comment {
			writer.Lock(name, comment, setOf(zone, name))
		}
	}
	for name := range zone.Locks {
		if _, ok := now[name]; !ok {
			writer.Unlock(name)
		}
	}
	s.seeOwn(z.Name())
	zone.Locks = now
	s.kept.Published[z.Name()] = zone
	return nil
}

// lockAgain keeps the new records of locked names, which someone has changed by hand.
func (s *Share) lockAgain(zone string, names []cluster.Name) {
	for _, name := range names {
		p := s.kept.Published[zone]
		s.node.At(zone, s.kept.Seen[zone]).Lock(name, p.Locks[name], setOf(p, name))
		s.seeOwn(zone)
	}
}

// setOf returns the records of name as published, or nil if there are none: a lock keeps what
// is served.
func setOf(p published, name cluster.Name) *cluster.RRSet {
	if set, ok := p.Sets[name]; ok {
		return &set
	}
	return nil
}

func (s *Share) publishOptions(ctx context.Context) error {
	options, err := s.Conf.Options(ctx)
	if err != nil {
		return err
	}
	for _, name := range sharedOptions {
		if !shareable(options, name) {
			continue
		}
		local, err := optionText(options, name)
		if err != nil {
			return err
		}
		was := s.kept.Options[name]
		if was.Local != local {
			// One that waits here for an apply is overwritten without having been seen.
			r := s.node.State.Global.Registers[optionKey+name]
			if was.Cluster != "" && string(r.Value) != was.Cluster {
				s.node.Override(optionKey + name)
			}
			s.node.SetGlobal(optionKey+name, json.RawMessage(local))
			s.kept.Options[name] = option{Cluster: local, Local: local}
		}
	}
	return nil
}

// optionText is an option in JSON, as the cluster has it.
func optionText(options *namedconf.Options, name string) (string, error) {
	data, err := json.Marshal(options.Values[name])
	if err != nil {
		return "", fmt.Errorf("publish the option %s: %w", name, err)
	}
	return string(data), nil
}

// shareable reports whether an option can go to other servers and come from them. One that
// bindhole cannot edit here, or could not set elsewhere, stays as each server has it.
func shareable(options *namedconf.Options, name string) bool {
	_, readOnly := options.ReadOnly[name]
	_, unaddable := options.Unaddable(name)
	return !readOnly && !unaddable
}

// read returns a zone as it can be shared, or why it cannot be.
func read(z *bind.Zone) (published, string, bool) {
	soa := z.SOA()
	zone := published{
		Serial: soa.Serial,
		Settings: settings{MName: soa.MName, RName: soa.RName, Refresh: soa.Refresh,
			Retry: soa.Retry, Expire: soa.Expire, Minimum: soa.Minimum, DefaultTTL: z.DefaultTTL()},
		Sets: map[cluster.Name]cluster.RRSet{},
		Read: time.Now(),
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
