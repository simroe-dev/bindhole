package share

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/statedir"
)

// Conflict is a write that is not served: a concurrent one has replaced it, or a rule keeps it
// out.
type Conflict struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // of cluster.Kind, or option, password or defaults
	Zone   string `json:"zone,omitempty"`
	Name   string `json:"name,omitempty"`   // of records and locks
	Type   string `json:"type,omitempty"`   // the same
	Option string `json:"option,omitempty"` // of named, or the login of a password
	// Lost is what is not served, and Served what is instead: records as {"data", "ttl"}, those
	// of a replaced zone that differ by "name type", a lock as {"locked", "comment"}, whether
	// a zone exists, or the value of the setting.
	Lost   json.RawMessage `json:"lost"`
	Served json.RawMessage `json:"served"`
	Server string          `json:"server"` // whose write was lost
	Time   time.Time       `json:"time"`
	Usable bool            `json:"usable"` // it can be used instead
}

// hidden stands for password hashes, which nobody needs to see.
var hidden = json.RawMessage(`"*"`)

type lockState struct {
	Locked  bool   `json:"locked"`
	Comment string `json:"comment,omitempty"`
}

// conflicts describes those that nobody has dismissed. The caller holds mu.
func (s *Share) conflicts() []Conflict {
	list := []Conflict{}
	for _, c := range s.node.Conflicts() {
		list = append(list, s.describe(c))
	}
	return list
}

// shortID is the ID that the API gives out, which fits into a URL.
func shortID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:8])
}

func (s *Share) describe(c cluster.Conflict) Conflict {
	d := Conflict{ID: shortID(c.ID), Zone: c.Zone, Lost: c.Value,
		Server: s.node.State.MemberName(c.Node), Time: time.UnixMilli(c.Time)}
	if c.Zone == "" {
		s.describeGlobal(&d, c.Key)
	} else {
		s.describeZone(&d, c.Key)
	}
	return d
}

func (s *Share) describeZone(d *Conflict, key string) {
	kind, name := cluster.Kind(key)
	d.Kind, d.Name, d.Type = kind, name.Owner, name.Type
	var view cluster.Zone
	if space, ok := s.node.State.Zones[d.Zone]; ok {
		view = space.Zone()
	}
	_, d.Usable = s.kept.Published[d.Zone] // only a zone that is here
	switch kind {
	case cluster.KindRecords:
		if set, ok := view.Sets[name]; ok {
			d.Served = encode(set)
		}
	case cluster.KindLock:
		var lost cluster.Lock
		_ = json.Unmarshal(d.Lost, &lost) // its writer wrote it
		comment, locked := view.Locks[name]
		d.Lost = encode(lockState{Locked: lost.Locked, Comment: lost.Comment})
		d.Served = encode(lockState{Locked: locked, Comment: comment})
	case cluster.KindSettings:
		d.Served = view.Settings
	case cluster.KindReplaced:
		d.Lost, d.Served = differingSets(d.Lost, view)
	case cluster.KindZone:
		var lost cluster.Life
		_ = json.Unmarshal(d.Lost, &lost)
		d.Lost, d.Served = encode(lost.Exists), encode(view.Exists)
		// The records of a lost new zone are not kept, so only a deletion can be used.
		d.Usable = d.Usable && !lost.Exists
	}
}

func (s *Share) describeGlobal(d *Conflict, key string) {
	d.Served, d.Usable = s.node.State.Global.Registers[key].Value, true
	switch {
	case strings.HasPrefix(key, optionKey):
		d.Kind, d.Option = "option", strings.TrimPrefix(key, optionKey)
	case strings.HasPrefix(key, passwordKey):
		d.Kind, d.Option = "password", strings.TrimPrefix(key, passwordKey)
		// Without an admin password, nobody could log in.
		d.Usable = d.Option != string(auth.Admin) || string(d.Lost) != `""`
		d.Lost, d.Served = hidden, hidden
	default:
		d.Kind = key
	}
}

// differingSets returns the records that a replaced zone had and view serves otherwise, and
// what view serves in their place.
func differingSets(replaced json.RawMessage, view cluster.Zone) (lost, served json.RawMessage) {
	var was map[cluster.Name]cluster.RRSet
	_ = json.Unmarshal(replaced, &was) // its writer wrote it
	changed := differing(view.Sets, was)
	now := map[cluster.Name]cluster.RRSet{}
	for name := range changed {
		now[name] = view.Sets[name]
	}
	return encode(changed), encode(now)
}

// encode turns a value of this package or the cluster into JSON, which cannot fail.
func encode(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

// findConflict returns the conflict with the short ID id.
func (s *Share) findConflict(id string) (cluster.Conflict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node == nil {
		return cluster.Conflict{}, refuse(NotInCluster, "This server is in no cluster.")
	}
	list := s.node.Conflicts()
	i := slices.IndexFunc(list, func(c cluster.Conflict) bool { return shortID(c.ID) == id })
	if i < 0 {
		return cluster.Conflict{}, refuse(NoSuchConflict,
			"There is no such conflict. Someone may have dismissed it.")
	}
	return list[i], nil
}

// DismissConflict hides a conflict on all servers.
func (s *Share) DismissConflict(id string) error {
	c, err := s.findConflict(id)
	if err != nil {
		return err
	}
	return s.publish(func() error {
		s.node.Dismiss(c.ID)
		return nil
	})
}

// UseConflict serves what a conflict has lost, as a change of this server, and dismisses it.
// It changes zones through zones, which may have the guardrails off. It returns what named has
// to do before it serves the change, which is shared by then, see Applied.
func (s *Share) UseConflict(
	ctx context.Context, id string, zones *bind.Zones,
) (statedir.Need, error) {
	c, err := s.findConflict(id)
	if err != nil {
		return statedir.NeedsNothing, err
	}
	need, err := s.useLost(ctx, zones, c)
	if err != nil {
		return statedir.NeedsNothing, err
	}
	return need, s.publish(func() error {
		s.node.Dismiss(c.ID)
		return nil
	})
}

func (s *Share) useLost(
	ctx context.Context, zones *bind.Zones, c cluster.Conflict,
) (statedir.Need, error) {
	if c.Zone == "" {
		return s.useSetting(ctx, c)
	}
	kind, name := cluster.Kind(c.Key)
	switch kind {
	case cluster.KindRecords:
		return statedir.NeedsReload, useRecords(ctx, zones, c, name)
	case cluster.KindReplaced:
		return statedir.NeedsReload, useReplaced(ctx, zones, c)
	case cluster.KindSettings:
		return statedir.NeedsReload, useSOA(ctx, zones, c)
	case cluster.KindLock:
		return statedir.NeedsNothing, s.useLock(ctx, zones, c, name)
	}
	return statedir.NeedsReconfig, useDeletion(ctx, zones, c)
}

func useRecords(
	ctx context.Context, zones *bind.Zones, c cluster.Conflict, name cluster.Name,
) error {
	var set cluster.RRSet // null, as for records removed, gives none
	if err := json.Unmarshal(c.Value, &set); err != nil {
		return err
	}
	_, err := zones.Update(ctx, c.Zone, func(z *bind.Zone) error {
		other := func(r bind.Record) bool {
			return !strings.EqualFold(r.Name, name.Owner) || r.Type != name.Type
		}
		records := slices.DeleteFunc(z.Records("", ""), func(r bind.Record) bool { return !other(r) })
		return z.SetRecords(append(records, recordsOf(name, set)...))
	})
	return err
}

func recordsOf(name cluster.Name, set cluster.RRSet) []bind.Record {
	var records []bind.Record
	for _, data := range set.Data {
		r := bind.Record{Name: name.Owner, Type: name.Type, TTL: set.TTL, Data: data}
		records = append(records, r)
	}
	return records
}

// useReplaced gives a zone the records that it had before its server joined.
func useReplaced(ctx context.Context, zones *bind.Zones, c cluster.Conflict) error {
	var sets map[cluster.Name]cluster.RRSet
	if err := json.Unmarshal(c.Value, &sets); err != nil {
		return err
	}
	var records []bind.Record
	for name, set := range sets {
		records = append(records, recordsOf(name, set)...)
	}
	_, err := zones.Update(ctx, c.Zone, func(z *bind.Zone) error { return z.SetRecords(records) })
	return err
}

func useSOA(ctx context.Context, zones *bind.Zones, c cluster.Conflict) error {
	var st settings
	if err := json.Unmarshal(c.Value, &st); err != nil {
		return err
	}
	_, err := zones.Update(ctx, c.Zone, func(z *bind.Zone) error {
		return z.SetSOA(bind.SOA{MName: st.MName, RName: st.RName, Serial: z.SOA().Serial,
			Refresh: st.Refresh, Retry: st.Retry, Expire: st.Expire, Minimum: st.Minimum},
			st.DefaultTTL)
	})
	return err
}

func useDeletion(ctx context.Context, zones *bind.Zones, c cluster.Conflict) error {
	var lost cluster.Life
	if err := json.Unmarshal(c.Value, &lost); err != nil {
		return err
	}
	if lost.Exists {
		return refuse(NoSuchConflict, "A zone that another server has made cannot be used.")
	}
	_, err := zones.Delete(ctx, c.Zone)
	return err
}

// useLock locks or unlocks as the lost write did, and publishes that at once, as always.
func (s *Share) useLock(
	ctx context.Context, zones *bind.Zones, c cluster.Conflict, name cluster.Name,
) error {
	var lost cluster.Lock
	if err := json.Unmarshal(c.Value, &lost); err != nil {
		return err
	}
	want := bind.RecordLock{Name: name.Owner, Type: name.Type, Comment: lost.Comment}
	err := zones.UnlockRecords(ctx, c.Zone, want) // also to change the comment
	if refused, ok := errors.AsType[*refusal.Error](err); ok && refused.Key == refusal.LockNotFound {
		err = nil
	}
	if err == nil && lost.Locked {
		_, err = zones.LockRecords(ctx, c.Zone, want)
	}
	if err != nil {
		return err
	}
	return s.Locks(c.Zone)
}

// useSetting takes a lost value of named, the web UI or the defaults.
func (s *Share) useSetting(ctx context.Context, c cluster.Conflict) (statedir.Need, error) {
	switch {
	case strings.HasPrefix(c.Key, optionKey):
		values := map[string]json.RawMessage{strings.TrimPrefix(c.Key, optionKey): c.Value}
		_, err := s.Conf.SetOptions(ctx, values)
		return statedir.NeedsReconfig, err
	case strings.HasPrefix(c.Key, passwordKey):
		return statedir.NeedsNothing, s.usePassword(ctx, c)
	}
	var defaults bind.ZoneDefaults
	if err := json.Unmarshal(c.Value, &defaults); err != nil {
		return statedir.NeedsNothing, err
	}
	if err := s.Zones.SetDefaults(defaults); err != nil {
		return statedir.NeedsNothing, err
	}
	return statedir.NeedsNothing, s.Defaults(defaults)
}

func (s *Share) usePassword(ctx context.Context, c cluster.Conflict) error {
	role := auth.Role(strings.TrimPrefix(c.Key, passwordKey))
	var text string
	if err := json.Unmarshal(c.Value, &text); err != nil {
		return err
	}
	var hash auth.Hash
	if err := hash.UnmarshalText([]byte(text)); err != nil {
		return err
	}
	if role == auth.Admin && !hash.IsSet() || s.logins == nil {
		return refuse(NoSuchConflict, "This password cannot be used.")
	}
	if err := s.logins.SetPassword(ctx, role, hash); err != nil {
		return err
	}
	return s.Password(role)
}
