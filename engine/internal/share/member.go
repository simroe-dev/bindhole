package share

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/courier"
	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/seal"
	"bindhole/engine/internal/statedir"
)

// The keys of what a Share refuses, see refusal.Error.
const (
	NeedsTLS       = "cluster_needs_tls"
	NotInCluster   = "cluster_none"
	InCluster      = "cluster_joined"
	BadJoin        = "cluster_bad_join"
	Refused        = "cluster_refused"
	Unreachable    = "cluster_unreachable"
	NoSuchServer   = "cluster_no_such_server"
	Unapplied      = "cluster_unapplied"
	NoSuchConflict = "cluster_no_such_conflict"
)

const (
	inviteFor   = time.Hour
	tellTimeout = 10 * time.Second // a server that leaves or is removed
)

// Why a join is refused.
const (
	noInvitation   = "There is no invitation: run bindhole cluster invite again."
	deadInvitation = "The join string does not work: it has been used, or is older than an hour."
)

// joinRequest is what the box of a new server holds.
type joinRequest struct {
	Version int            `json:"version"` // the protocol of the sender
	From    cluster.NodeID `json:"from"`
	Sent    time.Time      `json:"sent"`
	Token   string         `json:"token"`
	Confirm bool           `json:"confirm"` // without it, only a preview
	Member  cluster.Member `json:"member"`  // without URL, the server takes its address
	Port    uint16         `json:"port"`
}

type joinAnswer struct {
	Version int            `json:"version"` // the protocol of the sender
	To      cluster.NodeID `json:"to"`
	Sent    time.Time      `json:"sent"`
	Reply   []byte         `json:"reply"` // the nonce of the box answered
	State   cluster.State  `json:"state"`
}

// JoinRequest is what the admin of a new server asks.
type JoinRequest struct {
	Join    string `json:"join"`          // from bindhole cluster invite
	URL     string `json:"url,omitempty"` // where the others reach this server, if not its address
	Confirm bool   `json:"confirm"`       // without it, only a preview
}

// Preview says what joining changes on this server.
type Preview struct {
	Replaced  []string `json:"replaced"`  // zones that get the cluster's records
	Added     []string `json:"added"`     // zones that only this server has, which all get
	Options   []string `json:"options"`   // options of named that get the cluster's value
	Passwords bool     `json:"passwords"` // the web passwords become those of the cluster
	Joined    bool     `json:"joined"`
}

// certificate returns the TLS certificate of this server, which a cluster needs.
func (s *Share) certificate() ([]byte, error) {
	if s.Cert == nil {
		return nil, refuse(NeedsTLS, "A cluster needs TLS. Run the installer with --tls first.")
	}
	return s.Cert()
}

// Invite returns a join string for one new server, which reaches this one at url, or at its
// host name without one. A server without a cluster starts one.
func (s *Share) Invite(ctx context.Context, url string) (string, time.Time, error) {
	cert, err := s.certificate()
	if err != nil {
		return "", time.Time{}, err
	}
	if url == "" {
		url = "https://" + net.JoinHostPort(s.Name, strconv.Itoa(int(s.Port)))
	}
	if url, err = seal.CheckURL(url); err != nil {
		return "", time.Time{}, refuse(BadJoin, "%v", err)
	}
	// A new cluster gets what the files hold, so named has to use it.
	if !s.InCluster() {
		if err := s.requireApplied(ctx); err != nil {
			return "", time.Time{}, err
		}
	}
	if err := s.start(ctx); err != nil {
		return "", time.Time{}, err
	}
	if s.removed() {
		return "", time.Time{}, refuse(Refused, "This server has been removed: leave first.")
	}
	token, until := seal.NewToken(), time.Now().Add(inviteFor)
	var invite seal.Invite
	err = s.publish(func() error {
		maps.DeleteFunc(s.kept.Invites, expired)
		s.kept.Invites[tokenKey(token)] = until
		s.node.SetMember(s.kept.ID, cluster.Member{Name: s.Name, URL: url,
			Key: s.kept.Keys.Public, Cert: seal.CertHash(cert)})
		invite = seal.Invite{URL: url, Key: s.kept.Keys.Public, Token: token,
			Cert: seal.CertHash(cert)}
		return nil
	})
	return invite.String(), until, err
}

// removed reports whether this server has been removed from its cluster.
func (s *Share) removed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.node != nil && s.node.State.Removed(s.kept.ID)
}

func expired(_ string, until time.Time) bool { return !until.After(time.Now()) }

func tokenKey(token string) string { return hex.EncodeToString(seal.TokenHash(token)) }

// AnswerJoin lets in a server that holds a join string, from the address client.
func (s *Share) AnswerJoin(body []byte, client netip.Addr) ([]byte, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, refuse(Refused, "This is no message of a cluster.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.kept.Invites, expired)
	if s.node == nil || len(s.kept.Invites) == 0 {
		return nil, refuse(Refused, noInvitation)
	}
	req, err := s.openJoin(env)
	if err != nil {
		return nil, err
	}
	state := preview(s.node.State)
	if req.Confirm {
		if err := s.admit(req, client); err != nil {
			return nil, err
		}
		state = s.node.State
	}
	answer := joinAnswer{Version: protocol, To: req.From, Sent: time.Now(),
		Reply: env.Box[:nonceSize], State: state}
	data, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	box, err := s.kept.Keys.Seal(env.Key, data)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{Box: box})
}

// ExpectJoin refuses a join request unless its ticket, the hash of its token, is that of an
// open invitation. The API asks before it reads the request.
func (s *Share) ExpectJoin(ticket string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.kept.Invites, expired)
	if s.node == nil || len(s.kept.Invites) == 0 {
		return refuse(Refused, noInvitation)
	}
	if _, ok := s.kept.Invites[ticket]; !ok {
		return refuse(Refused, deadInvitation)
	}
	return nil
}

// openJoin reads a join request, whose token has to be that of an invitation.
func (s *Share) openJoin(env envelope) (joinRequest, error) {
	refused := refuse(Refused, deadInvitation)
	plain, err := s.kept.Keys.Open(env.Key, env.Box)
	if err != nil {
		return joinRequest{}, refused
	}
	var req joinRequest
	if err := json.Unmarshal(plain, &req); err != nil {
		return joinRequest{}, refused
	}
	if err := checkProtocol(req.Version, protocol); err != nil {
		return joinRequest{}, refuse(Refused, "%v", err)
	}
	if err := checkClock(req.Sent); err != nil {
		return joinRequest{}, refuse(Refused, "%v", err)
	}
	_, invited := s.kept.Invites[tokenKey(req.Token)]
	_, member := s.node.State.Members()[req.From]
	if !invited || !bytes.Equal(req.Member.Key, env.Key) || req.From == "" || member ||
		s.node.State.Removed(req.From) || s.node.State.Removed(s.kept.ID) {
		return joinRequest{}, refused
	}
	return req, nil
}

// admit uses up the invitation and writes the new server.
func (s *Share) admit(req joinRequest, client netip.Addr) error {
	member := req.Member
	if member.URL == "" {
		member.URL = "https://" + netip.AddrPortFrom(client, req.Port).String()
	}
	url, err := seal.CheckURL(member.URL)
	if err != nil {
		return refuse(BadJoin, "%v", err)
	}
	member.URL = url
	delete(s.kept.Invites, tokenKey(req.Token))
	s.node.SetMember(req.From, member)
	s.wake()
	slog.Info("a server joined the cluster", "name", member.Name, "url", member.URL)
	return s.save()
}

// preview is a copy of state for a server that has not joined: without password hashes, and
// without conflicts, whose values can be such hashes.
func preview(state cluster.State) cluster.State {
	global := state.Global.Clone()
	for key, r := range global.Registers {
		switch {
		case strings.HasPrefix(key, passwordKey):
			r.Value = json.RawMessage(`"*"`)
			global.Registers[key] = r
		case cluster.IsConflict(key):
			delete(global.Registers, key)
		}
	}
	return cluster.State{Global: global, Zones: state.Zones}
}

// joining is what this server sends to join, and what it needs to read the answer.
type joining struct {
	req    joinRequest
	invite seal.Invite
	keys   seal.Keys
}

// Join makes this server one of the cluster of the join string, or says what that would
// change.
func (s *Share) Join(ctx context.Context, r JoinRequest) (Preview, error) {
	j, err := s.prepareJoin(ctx, r)
	if err != nil {
		return Preview{}, err
	}
	state, err := s.askToJoin(ctx, j)
	if err != nil {
		return Preview{}, err
	}
	p, err := s.changesBy(ctx, state)
	if err != nil || !r.Confirm {
		return p, err
	}
	p.Joined = true
	return p, s.enter(ctx, j.req.From, j.keys, state)
}

// prepareJoin checks that this server can join, and makes its request and keys.
func (s *Share) prepareJoin(ctx context.Context, r JoinRequest) (joining, error) {
	cert, err := s.canJoin(ctx)
	if err != nil {
		return joining{}, err
	}
	invite, err := seal.ParseInvite(r.Join)
	if err != nil {
		return joining{}, refuse(BadJoin, "Wrong join string: %v.", err)
	}
	url := r.URL
	if url != "" {
		if url, err = seal.CheckURL(url); err != nil {
			return joining{}, refuse(BadJoin, "%v", err)
		}
	}
	keys, err := seal.NewKeys()
	req := joinRequest{Version: protocol, From: cluster.NodeID(rand.Text()), Sent: time.Now(),
		Token: invite.Token, Confirm: r.Confirm, Port: s.Port,
		Member: cluster.Member{Name: s.Name, URL: url, Key: keys.Public,
			Cert: seal.CertHash(cert)}}
	return joining{req: req, invite: invite, keys: keys}, err
}

func (s *Share) canJoin(ctx context.Context) ([]byte, error) {
	if s.InCluster() {
		return nil, refuse(InCluster, "This server is in a cluster already.")
	}
	if err := s.requireApplied(ctx); err != nil {
		return nil, err
	}
	return s.certificate()
}

// requireApplied refuses while named does not use all changes of this server.
func (s *Share) requireApplied(ctx context.Context) error {
	var boot time.Time
	if status, err := s.Named.Status(ctx); err == nil {
		boot = status.BootTime
	}
	if s.Pending.Get(boot) != statedir.NeedsNothing {
		return refuse(Unapplied, "Apply the changes of this server first.")
	}
	return nil
}

// askToJoin sends a join request to the inviting server, and returns the state it answers.
func (s *Share) askToJoin(ctx context.Context, j joining) (cluster.State, error) {
	var none cluster.State
	invite, keys, req := j.invite, j.keys, j.req
	data, err := json.Marshal(req)
	if err != nil {
		return none, err
	}
	box, err := keys.Seal(invite.Key, data)
	if err != nil {
		return none, err
	}
	body, err := json.Marshal(envelope{Key: keys.Public, Box: box})
	if err != nil {
		return none, err
	}
	res, err := s.Courier.Do(ctx, courier.Request{
		URL: invite.URL + joinPath, Cert: invite.Cert, Ticket: tokenKey(req.Token), Body: body,
	})
	if err != nil {
		return none, refuse(Unreachable, "Cannot join at %s: %v.", invite.URL, err)
	}
	answer, err := readJoinAnswer(keys, invite.Key, res)
	if err == nil && (answer.To != req.From || !bytes.Equal(answer.Reply, box[:nonceSize])) {
		err = errors.New("it answers another request")
	}
	if err == nil {
		err = checkClock(answer.Sent)
	}
	if err != nil {
		return none, refuse(Unreachable, "Cannot join at %s: %v.", invite.URL, err)
	}
	return answer.State, nil
}

func readJoinAnswer(keys seal.Keys, from, body []byte) (joinAnswer, error) {
	var env envelope
	var answer joinAnswer
	if err := json.Unmarshal(body, &env); err != nil {
		return answer, err
	}
	plain, err := keys.Open(from, env.Box)
	if err != nil {
		return answer, err
	}
	err = json.Unmarshal(plain, &answer)
	if err == nil {
		err = checkProtocol(answer.Version, protocol)
	}
	if err == nil && answer.State.Global == nil {
		err = errors.New("it sends no state")
	}
	return answer, err
}

// changesBy says what joining the cluster of state would change on this server.
func (s *Share) changesBy(ctx context.Context, state cluster.State) (Preview, error) {
	p := Preview{Replaced: []string{}, Added: []string{}, Options: []string{}}
	names, err := s.Zones.List()
	if err != nil {
		return p, err
	}
	for _, name := range names {
		space, ok := state.Zones[name]
		if !ok || space == nil || !space.Zone().Exists {
			p.Added = append(p.Added, name)
			continue
		}
		local, err := s.replaceable(name)
		if err != nil {
			return p, err
		}
		if differs(local, space.Zone()) {
			p.Replaced = append(p.Replaced, name)
		}
	}
	options, err := s.Conf.Options(ctx)
	if err != nil {
		return p, err
	}
	for _, name := range sharedOptions {
		r, ok := state.Global.Registers[optionKey+name]
		local, err := optionText(options, name)
		if err != nil {
			return p, err
		}
		if ok && shareable(options, name) && string(r.Value) != local {
			p.Options = append(p.Options, name)
		}
	}
	_, p.Passwords = state.Global.Registers[passwordKey+"admin"]
	return p, nil
}

// replaceable reads a zone that the cluster's one is to replace.
func (s *Share) replaceable(name string) (published, error) {
	z, err := s.Zones.Get(name)
	var reason string
	if refused, ok := errors.AsType[*refusal.Error](err); ok {
		reason = refused.Message
	} else if err != nil {
		return published{}, err
	} else if local, why, ok := read(z); ok {
		return local, nil
	} else {
		reason = why
	}
	return published{}, refuse(BadJoin, "The cluster has the zone %s too, and bindhole cannot "+
		"replace the one here: %s Delete it here first.", name, reason)
}

// differs reports whether the zone of the cluster would change the one here.
func differs(local published, view cluster.Zone) bool {
	st, err := settingsOf(view)
	return err != nil || st != local.Settings || len(differing(local.Sets, view.Sets)) > 0
}

// enter takes over the state of the cluster that this server joins: its zones, options and
// passwords replace those here, and zones that only this server has are added to it.
func (s *Share) enter(
	ctx context.Context, id cluster.NodeID, keys seal.Keys, state cluster.State,
) error {
	names, err := s.Zones.List()
	if err != nil {
		return err
	}
	options, err := s.Conf.Options(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.node != nil {
		s.mu.Unlock()
		return refuse(InCluster, "This server is in a cluster already.")
	}
	err = s.takeOver(id, keys, state, names)
	for _, name := range sharedOptions {
		local, textErr := optionText(options, name)
		s.kept.Options[name] = option{Local: local} // apply takes the cluster's
		err = errors.Join(err, textErr)
	}
	err = errors.Join(err, s.save())
	s.wake() // Run applies the state
	s.mu.Unlock()
	return err
}

func (s *Share) takeOver(
	id cluster.NodeID, keys seal.Keys, state cluster.State, names []string,
) error {
	s.node = cluster.LoadNode(id, state, time.Now)
	s.kept = newKept()
	s.kept.ID, s.kept.Keys = id, keys
	s.kept.Passwords["admin"], s.kept.Passwords["viewer"] = "*", "*" // take the cluster's
	for zone, space := range s.node.State.Zones {
		s.kept.Seen[zone] = space.VV.Join(nil)
	}
	var failed []error
	for _, name := range names {
		if space, ok := s.node.State.Zones[name]; ok && space.Zone().Exists {
			if err := s.replaceZone(name); err != nil {
				// A later publish of it is then a conflict, not a change of the cluster's.
				delete(s.kept.Seen, name)
				failed = append(failed, err)
			}
		} else {
			failed = append(failed, s.publishZone(name, statedir.NeedsReload, time.Now()))
		}
	}
	return errors.Join(failed...)
}

// replaceZone notes the zone here as published, so that apply replaces it by the cluster's
// one, and lists it as a conflict if that changes it.
func (s *Share) replaceZone(name string) error {
	local, err := s.replaceable(name)
	if err != nil {
		return err
	}
	if differs(local, s.node.State.Zones[name].Zone()) {
		s.node.Replaced(name, local.Sets)
	}
	local.Serial = 0 // so that apply writes it
	s.kept.Published[name] = local
	return nil
}

// Leave takes this server out of its cluster. Its files stay as they are.
func (s *Share) Leave(ctx context.Context) error {
	s.mu.Lock()
	if s.node == nil {
		s.mu.Unlock()
		return refuse(NotInCluster, "This server is in no cluster.")
	}
	s.node.RemoveMember(s.kept.ID)
	members := s.node.State.Members()
	err := s.save()
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, tellTimeout)
	defer cancel()
	// All at once, so that one that does not answer leaves the others their time.
	var telling sync.WaitGroup
	for id, member := range members {
		telling.Go(func() { s.tell(ctx, id, member) })
	}
	telling.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.node, s.kept = nil, newKept()
	clear(s.peers)
	clear(s.waiting)
	clear(s.problems)
	s.showWaiting()
	return errors.Join(err, os.Remove(s.path()))
}

// Remove takes another server out of the cluster for good.
func (s *Share) Remove(ctx context.Context, id cluster.NodeID) error {
	member, err := s.remove(id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, tellTimeout)
	defer cancel()
	s.tell(ctx, id, member) // so that it knows, if it runs
	return nil
}

func (s *Share) remove(id cluster.NodeID) (cluster.Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node == nil {
		return cluster.Member{}, refuse(NotInCluster, "This server is in no cluster.")
	}
	if id == s.kept.ID {
		return cluster.Member{}, refuse(NoSuchServer, "To take this server out, leave the cluster.")
	}
	member, ok := s.node.State.Members()[id]
	if !ok {
		return cluster.Member{}, refuse(NoSuchServer, "There is no such server in the cluster.")
	}
	s.node.RemoveMember(id)
	delete(s.peers, id)
	s.wake()
	return member, s.save()
}

// tell sends a server the global state, which says who is in the cluster, and ignores what it
// answers.
func (s *Share) tell(ctx context.Context, id cluster.NodeID, member cluster.Member) {
	s.mu.Lock()
	if s.node == nil {
		s.mu.Unlock()
		return
	}
	msg := message{Kind: syncKind, To: id, Digest: s.node.State.Digest(),
		State: cluster.State{Global: s.node.State.Global.Clone()}}
	_, req, err := s.post(member, msg)
	s.mu.Unlock()
	if err == nil {
		_, err = s.Courier.Do(ctx, req)
	}
	if err != nil {
		slog.Warn("cannot tell a server", "server", member.Name, "error", err)
	}
}

// refreshMember writes the certificate of this server again after a renewal, so that the
// others go on to trust it. Run calls it each time it wakes, so without a renewal it must not
// wake Run.
func (s *Share) refreshMember() {
	cert, err := s.certificate()
	if err != nil {
		return // without TLS there is no cluster
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node == nil {
		return
	}
	me, ok := s.node.State.Members()[s.kept.ID]
	if !ok || bytes.Equal(me.Cert, seal.CertHash(cert)) {
		return
	}
	me.Cert = seal.CertHash(cert)
	s.node.SetMember(s.kept.ID, me)
	if err := s.save(); err != nil {
		slog.Warn("cannot publish the new certificate", "error", err)
	}
	s.wake()
}

// Status is the cluster as this server sees it.
type Status struct {
	Cluster   bool              `json:"cluster"`
	ID        cluster.NodeID    `json:"id,omitempty"`
	Removed   bool              `json:"removed,omitempty"` // this server
	Members   []MemberStatus    `json:"members"`
	Waiting   []string          `json:"waiting"`  // zones and options that wait for an apply
	Problems  map[string]string `json:"problems"` // those that do not follow the cluster
	Conflicts []Conflict        `json:"conflicts"`
}

// MemberStatus is a server of the cluster.
type MemberStatus struct {
	ID          cluster.NodeID `json:"id"`
	Name        string         `json:"name"`
	URL         string         `json:"url"`
	Self        bool           `json:"self,omitempty"`
	LastContact time.Time      `json:"last_contact,omitzero"`
	Problem     string         `json:"problem,omitempty"`
}

// Status returns the cluster as this server sees it.
func (s *Share) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Members: []MemberStatus{}, Waiting: []string{}, Problems: map[string]string{},
		Conflicts: []Conflict{}}
	if s.node == nil {
		return st
	}
	st.Cluster, st.ID, st.Removed = true, s.kept.ID, s.node.State.Removed(s.kept.ID)
	st.Members = s.memberStatus()
	st.Waiting = append(st.Waiting, slices.Sorted(maps.Keys(s.waiting))...)
	maps.Copy(st.Problems, s.kept.Unshared)
	maps.Copy(st.Problems, s.problems)
	st.Conflicts = s.conflicts()
	return st
}

func (s *Share) memberStatus() []MemberStatus {
	var list []MemberStatus
	for id, m := range s.node.State.Members() {
		st := MemberStatus{ID: id, Name: m.Name, URL: m.URL, Self: id == s.kept.ID}
		if p, ok := s.peers[id]; ok {
			// Whole seconds in UTC, as jq of bindhole cluster status reads them.
			st.LastContact, st.Problem = p.contact.UTC().Truncate(time.Second), p.problem
		}
		list = append(list, st)
	}
	slices.SortFunc(list, func(a, b MemberStatus) int {
		return strings.Compare(a.Name+" "+string(a.ID), b.Name+" "+string(b.ID))
	})
	return list
}
