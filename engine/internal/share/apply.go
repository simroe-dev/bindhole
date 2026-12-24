package share

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
)

// How long named gets to load a changed zone, checked every checkEvery.
const (
	checkTimes = 20
	checkEvery = 250 * time.Millisecond
)

// changes is what applying the state has done.
type changes struct {
	blocked bool // named.conf has changes that wait for an apply here
	saved   bool // the state file has to be written
}

// apply writes into the files what other servers have changed, and has named use it.
func (s *Share) apply(ctx context.Context) error {
	s.mu.Lock()
	if s.node == nil {
		s.mu.Unlock()
		return nil
	}
	passwords := s.newPasswords()
	err := s.applyFiles(ctx)
	s.mu.Unlock()
	return errors.Join(err, s.setPasswords(ctx, passwords))
}

// applyFiles does all but the passwords. A zone with changes here that are not applied waits
// for them.
func (s *Share) applyFiles(ctx context.Context) error {
	names, err := s.Zones.List()
	if err != nil {
		return err
	}
	todo := changes{blocked: s.blocked(ctx)}
	before := s.node.State.Digest()
	clear(s.waiting)
	clear(s.problems)
	for _, zone := range slices.Sorted(maps.Keys(s.node.State.Zones)) {
		err := s.applyZone(ctx, zone, names, &todo)
		switch {
		case errors.Is(err, bind.ErrEdited):
			// An apply does not help a zone that cannot be shared.
			if s.kept.Unshared[zone] == "" {
				s.waiting[zone] = true
			}
		case err != nil:
			slog.Warn("cannot apply the changes of the cluster", "zone", zone, "error", err)
			s.problems[zone] = err.Error()
		}
	}
	err = errors.Join(s.applyOptions(ctx, &todo), s.applyDefaults(&todo))
	s.showWaiting()
	// Applying can write too: a raised serial, or a reverted change, for the others.
	if !reflect.DeepEqual(before, s.node.State.Digest()) {
		todo.saved = true
		s.wake()
	}
	if todo.saved {
		err = errors.Join(err, s.save()) // before named reads, in case of a crash
	}
	read, useErr := s.use(ctx, todo.blocked)
	if read {
		err = errors.Join(err, s.save())
	}
	return errors.Join(err, useErr)
}

// blocked reports whether named.conf has changes that wait for an apply here, which a
// reconfig would use too.
func (s *Share) blocked(ctx context.Context) bool {
	var boot time.Time // unknown if named does not answer
	if status, err := s.Named.Status(ctx); err == nil {
		boot = status.BootTime
	}
	return s.Pending.Has(bind.NeedsReconfig, boot)
}

// applyZone brings one zone up to the state; files are the zones with a file here.
// bind.ErrEdited means that it waits.
func (s *Share) applyZone(
	ctx context.Context, zone string, files []string, todo *changes,
) error {
	view := s.node.State.Zones[zone].Zone()
	old, known := s.kept.Published[zone]
	hasFile := slices.Contains(files, zone)
	switch {
	case !view.Exists && !view.Deleted:
		return nil
	case !view.Exists && !hasFile:
		delete(s.kept.Published, zone)
		delete(s.kept.Unshared, zone) // such as fileGone
		return nil
	case hasFile != known: // added or deleted here, and not applied yet
		return bind.ErrEdited
	case view.Exists && hasFile && s.upToDate(zone, old, view):
		return nil
	case todo.blocked && view.Exists != hasFile:
		return bind.ErrEdited
	case !view.Exists:
		return s.discard(ctx, zone, old, todo)
	case !hasFile:
		return s.adopt(ctx, zone, view, todo)
	}
	return s.mirror(ctx, zone, old, view, todo)
}

func (s *Share) upToDate(zone string, old published, view cluster.Zone) bool {
	return old.Serial == view.Serial && s.kept.Seen[zone].Covers(s.node.State.Zones[zone].VV)
}

// discard deletes a zone that another server has deleted.
func (s *Share) discard(
	ctx context.Context, zone string, old published, todo *changes,
) error {
	if err := s.Zones.Discard(ctx, zone, unedited(old)); err != nil {
		return err
	}
	delete(s.kept.Published, zone)
	s.kept.Seen[zone] = s.node.State.Zones[zone].VV.Join(nil)
	s.kept.Reconfig, todo.saved = true, true
	slog.Info("zone deleted on another server", "zone", zone)
	return nil
}

// adopt creates a zone that another server has added.
func (s *Share) adopt(
	ctx context.Context, zone string, view cluster.Zone, todo *changes,
) error {
	want, err := content(view)
	if err != nil {
		return err
	}
	z, err := s.Zones.Adopt(ctx, zone, want)
	if refused, ok := errors.AsType[*bind.Error](err); ok && refused.Key == bind.ZoneExists {
		return bind.ErrEdited
	}
	if err != nil {
		return err
	}
	s.kept.Reconfig, s.kept.Reload[zone], todo.saved = true, true, true
	slog.Info("zone of another server added", "zone", zone)
	return s.written(ctx, zone, z, view)
}

// mirror writes the changes of other servers into the file of a zone.
func (s *Share) mirror(
	ctx context.Context, zone string, old published, view cluster.Zone, todo *changes,
) error {
	z, err := s.mirrorView(ctx, zone, old, view)
	if isRejected(err) {
		z, err = s.revert(ctx, zone, old, view, err)
	}
	if err != nil {
		return err
	}
	if z.SOA().Serial != old.Serial {
		s.kept.Reload[zone] = true
	}
	todo.saved = true
	return s.written(ctx, zone, z, s.node.State.Zones[zone].Zone())
}

func (s *Share) mirrorView(
	ctx context.Context, zone string, old published, view cluster.Zone,
) (*bind.Zone, error) {
	want, err := content(view)
	if err != nil {
		return nil, err
	}
	return s.Zones.Mirror(ctx, zone, want, unedited(old))
}

func isRejected(err error) bool {
	refused, ok := errors.AsType[*bind.Error](err)
	return ok && refused.Key == bind.ZoneRejected
}

// written notes that the file of a zone holds now what the cluster has, and sets its locks.
func (s *Share) written(
	ctx context.Context, zone string, z *bind.Zone, view cluster.Zone,
) error {
	now, reason, ok := read(z)
	if !ok {
		return errors.New(reason)
	}
	s.node.RaiseSerial(zone, now.Serial)
	now.Locks = view.Locks
	s.kept.Published[zone] = now
	s.kept.Seen[zone] = s.node.State.Zones[zone].VV.Join(nil)
	return s.Zones.SetRecordLocks(ctx, zone, recordLocks(view.Locks))
}

// difference is something that the cluster changes in a zone.
type difference struct {
	name    cluster.Name // the zero Name for the SOA values
	written cluster.Stamp
}

// differences lists what view changes of old, the latest first.
func (s *Share) differences(zone string, old published, view cluster.Zone) []difference {
	space := s.node.State.Zones[zone]
	var list []difference
	for name := range differing(old.Sets, view.Sets) {
		list = append(list, difference{name: name, written: space.Written(name)})
	}
	if st, err := settingsOf(view); err != nil || st != old.Settings {
		list = append(list, difference{written: space.SettingsWritten()})
	}
	slices.SortFunc(list, func(a, b difference) int { return b.written.Compare(a.written) })
	return list
}

// revert undoes the latest changes of other servers until named-checkzone accepts the zone,
// as a change of its own that all servers get. If that does not help, it returns refusal.
func (s *Share) revert(
	ctx context.Context, zone string, old published, view cluster.Zone, refusal error,
) (*bind.Zone, error) {
	back := view
	back.Sets = maps.Clone(view.Sets)
	sets := map[cluster.Name]cluster.RRSet{}
	var soa *settings
	for _, d := range s.differences(zone, old, view) {
		if d.name == (cluster.Name{}) {
			data, err := json.Marshal(old.Settings)
			if err != nil {
				return nil, err
			}
			back.Settings, soa = data, &old.Settings
		} else {
			sets[d.name] = old.Sets[d.name]
			back.Sets[d.name] = old.Sets[d.name]
		}
		z, err := s.mirrorView(ctx, zone, old, back)
		if err == nil {
			s.takeBack(zone, sets, soa)
			return z, nil
		}
		if !isRejected(err) {
			return nil, err
		}
	}
	return nil, refusal
}

// takeBack writes the reverted values, so that all servers have them.
func (s *Share) takeBack(zone string, sets map[cluster.Name]cluster.RRSet, soa *settings) {
	s.node.Revert(zone, sets)
	if soa != nil {
		s.node.RevertSettings(zone, *soa)
	}
	slog.Warn("undid changes of other servers that named-checkzone refuses", "zone", zone)
}

func settingsOf(view cluster.Zone) (settings, error) {
	var st settings
	if err := json.Unmarshal(view.Settings, &st); err != nil {
		return settings{}, fmt.Errorf("read the SOA values of the cluster: %w", err)
	}
	return st, nil
}

// content is a zone of the state as bind writes it.
func content(view cluster.Zone) (bind.Content, error) {
	st, err := settingsOf(view)
	if err != nil {
		return bind.Content{}, err
	}
	c := bind.Content{
		SOA: bind.SOA{MName: st.MName, RName: st.RName, Serial: view.Serial, Refresh: st.Refresh,
			Retry: st.Retry, Expire: st.Expire, Minimum: st.Minimum},
		DefaultTTL: st.DefaultTTL,
	}
	for _, name := range slices.SortedFunc(maps.Keys(view.Sets), compareNames) {
		set := view.Sets[name]
		for _, data := range set.Data {
			r := bind.Record{Name: name.Owner, Type: name.Type, TTL: set.TTL, Data: data}
			c.Records = append(c.Records, r)
		}
	}
	return c, nil
}

func compareNames(a, b cluster.Name) int {
	return strings.Compare(a.Owner+" "+a.Type, b.Owner+" "+b.Type)
}

func recordLocks(locks map[cluster.Name]string) []bind.RecordLock {
	var list []bind.RecordLock
	for _, name := range slices.SortedFunc(maps.Keys(locks), compareNames) {
		l := bind.RecordLock{Name: name.Owner, Type: name.Type, Comment: locks[name]}
		list = append(list, l)
	}
	return list
}

// unedited says whether a file still holds what this server published or wrote last.
func unedited(old published) bind.Expect {
	return func(z *bind.Zone) bool {
		now, _, ok := read(z)
		return ok && now.Settings == old.Settings && reflect.DeepEqual(now.Sets, old.Sets)
	}
}

// applyOptions sets the options of the cluster that named.conf does not have.
func (s *Share) applyOptions(ctx context.Context, todo *changes) error {
	options, err := s.Conf.Options(ctx)
	if err != nil {
		return err
	}
	values, err := s.newOptions(options)
	if err != nil || len(values) == 0 {
		return err
	}
	if todo.blocked {
		for name := range values {
			s.waiting["option "+name] = true
		}
		return nil
	}
	if values = s.setOptions(ctx, values); len(values) == 0 {
		return nil
	}
	s.kept.Reconfig, todo.saved = true, true
	if options, err = s.Conf.Options(ctx); err != nil {
		return err
	}
	for name, value := range values {
		local, err := optionText(options, name)
		if err != nil {
			return err
		}
		s.kept.Options[name] = option{Cluster: string(value), Local: local}
	}
	return nil
}

// setOptions writes the values, and returns those that named.conf has now. If it cannot take all
// of them, they are written one at a time, so that one does not hold back the others.
func (s *Share) setOptions(
	ctx context.Context, values map[string]json.RawMessage,
) map[string]json.RawMessage {
	if _, err := s.Conf.SetOptions(ctx, values); err == nil {
		return values
	}
	written := map[string]json.RawMessage{}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		one := map[string]json.RawMessage{name: values[name]}
		if _, err := s.Conf.SetOptions(ctx, one); err != nil {
			slog.Warn("cannot set an option of the cluster", "option", name, "error", err)
			s.problems["option "+name] = err.Error()
			continue
		}
		written[name] = values[name]
	}
	return written
}

// newOptions are the values that other servers have set, but for those changed here and not
// applied yet.
func (s *Share) newOptions(options *bind.Options) (map[string]json.RawMessage, error) {
	values := map[string]json.RawMessage{}
	for _, name := range sharedOptions {
		r, ok := s.node.State.Global.Registers[optionKey+name]
		was := s.kept.Options[name]
		if !ok || string(r.Value) == was.Cluster {
			continue
		}
		local, err := optionText(options, name)
		if err != nil {
			return nil, err
		}
		if !shareable(options, name) {
			s.keptOwn(options, name, string(r.Value) != local)
			continue
		}
		if local != was.Local {
			s.waiting["option "+name] = true
			continue
		}
		values[name] = r.Value
	}
	return values, nil
}

// keptOwn notes an option that stays as it is here although the cluster has another value.
func (s *Share) keptOwn(options *bind.Options, name string, differs bool) {
	if entry, unaddable := options.Unaddable(name); unaddable && differs {
		s.problems["option "+name] = fmt.Sprintf("This server keeps its own %s, as bindhole "+
			"cannot set its entry %s on the others.", name, entry)
	}
}

func (s *Share) applyDefaults(todo *changes) error {
	r, ok := s.node.State.Global.Registers[defaultsKey]
	if !ok || string(r.Value) == s.kept.Defaults {
		return nil
	}
	var defaults bind.ZoneDefaults
	if err := json.Unmarshal(r.Value, &defaults); err != nil {
		return fmt.Errorf("read the defaults of the cluster: %w", err)
	}
	if err := s.Zones.SetDefaults(defaults); err != nil {
		return err
	}
	s.kept.Defaults, todo.saved = string(r.Value), true
	return nil
}

// use has named read what is due, checks that it serves the new serials, and reports whether
// some of it is done.
func (s *Share) use(ctx context.Context, blocked bool) (bool, error) {
	done := false
	if s.kept.Reconfig {
		if blocked {
			return false, nil // it would use changes here that wait for an apply
		}
		if err := s.Named.Reconfig(ctx); err != nil {
			return false, fmt.Errorf("named cannot use the changes of the cluster: %w", err)
		}
		s.kept.Reconfig, done = false, true
	}
	for _, zone := range slices.Sorted(maps.Keys(s.kept.Reload)) {
		if _, ok := s.kept.Published[zone]; ok {
			if err := s.reload(ctx, zone); err != nil {
				slog.Warn("named does not serve a zone of the cluster yet", "zone", zone, "error", err)
				s.problems[zone] = err.Error()
				continue // and try again
			}
		}
		delete(s.kept.Reload, zone)
		done = true
	}
	return done, nil
}

// reload has named read a zone again, and waits until it serves it.
func (s *Share) reload(ctx context.Context, zone string) error {
	if err := s.Named.ReloadZone(ctx, zone); err != nil {
		return err
	}
	return s.serves(ctx, zone)
}

// serves waits until named serves the serial of the file of a zone.
func (s *Share) serves(ctx context.Context, zone string) error {
	if s.Dig.Path == "" {
		return nil
	}
	want := strconv.FormatUint(uint64(s.kept.Published[zone].Serial), 10)
	var asked error
	for range checkTimes {
		answer, err := s.Dig.Ask(ctx, s.Conf.LocalAddress(), zone, "@", "SOA")
		if err == nil && hasSerial(answer, want) {
			return nil
		}
		asked = err
		select {
		case <-time.After(checkEvery):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.Join(fmt.Errorf("named does not serve serial %s yet", want), asked)
}

func hasSerial(answer bind.Answer, serial string) bool {
	return slices.ContainsFunc(answer.Records, func(r bind.Answered) bool {
		fields := strings.Fields(r.Data)
		return r.Type == "SOA" && len(fields) > 2 && fields[2] == serial
	})
}

// newPasswords returns the web passwords that other servers have changed.
func (s *Share) newPasswords() map[auth.Role]auth.Hash {
	passwords := map[auth.Role]auth.Hash{}
	for _, role := range []auth.Role{auth.Admin, auth.Viewer} {
		r, ok := s.node.State.Global.Registers[passwordKey+string(role)]
		var text string
		if !ok || json.Unmarshal(r.Value, &text) != nil || text == s.kept.Passwords[role] {
			continue
		}
		var hash auth.Hash
		// Without an admin password, nobody could log in.
		if hash.UnmarshalText([]byte(text)) == nil && (role != auth.Admin || hash.IsSet()) {
			passwords[role] = hash
		}
	}
	return passwords
}

// setPasswords gives them to the web UI, without the lock of the share: whoever sets a
// password holds the logins and then publishes it.
func (s *Share) setPasswords(ctx context.Context, passwords map[auth.Role]auth.Hash) error {
	if s.logins == nil {
		return nil
	}
	var failed []error
	for role, hash := range passwords {
		if err := s.logins.SetPassword(ctx, role, hash); err != nil {
			failed = append(failed, fmt.Errorf("set the %s password of the cluster: %w", role, err))
			continue
		}
		slog.Info("web password set on another server", "role", role)
		failed = append(failed, s.publish(func() error {
			s.kept.Passwords[role] = hash.String()
			return nil
		}))
	}
	return errors.Join(failed...)
}
