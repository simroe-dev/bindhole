package share

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/courier"
	"bindhole/engine/internal/refusal"
)

const (
	syncEvery = 30 * time.Second
	// maxSkew is how far the clocks of two servers may differ, as the later write wins.
	maxSkew = 5 * time.Minute
	// maxBatch is about how much of the state one message carries.
	maxBatch  = 1 << 20
	maxRounds = 20 // in a row with one server
)

// protocol is the version of the state file and of the messages between servers. A change that
// an older bindhole could take wrong raises it. piecesProtocol is that of a message with a
// piece of a zone, which an older one would ignore.
const (
	protocol       = 1
	piecesProtocol = 2
)

// The paths of the other servers' routes.
const (
	syncPath = "/api/cluster/sync"
	joinPath = "/api/cluster/join"
)

// The kinds of messages.
const (
	syncKind   = "sync"
	answerKind = "answer"
	ticketKind = "ticket" // see Share.ticket
)

// envelope is what goes over the network: the box can be read by its addressee only.
type envelope struct {
	From cluster.NodeID `json:"from,omitempty"`
	Key  []byte         `json:"key,omitempty"` // of a server that wants to join
	Box  []byte         `json:"box"`
}

// message is what the box of a sync or its answer holds.
type message struct {
	Version int            `json:"version"` // the protocol of the sender
	Kind    string         `json:"kind"`
	From    cluster.NodeID `json:"from"`
	To      cluster.NodeID `json:"to"`
	Sent    time.Time      `json:"sent"`
	Reply   []byte         `json:"reply,omitempty"` // the nonce of the box answered
	Digest  cluster.Digest `json:"digest"`          // of the sender's state
	State   cluster.State  `json:"state"`           // that the receiver lacks
	More    bool           `json:"more,omitempty"`  // than fits in this message
	Piece   *piece         `json:"piece,omitempty"` // of a zone that the receiver lacks
	// Has is how far the sender has come with zones that come to it in pieces.
	Has map[string]progress `json:"has,omitempty"`
}

// peer is what this server knows of another one.
type peer struct {
	digest  cluster.Digest // what it has, as it said last
	contact time.Time      // the last message
	problem string         // of the last exchange
	busy    bool           // an exchange is running
	again   bool           // and another one has to follow

	has      map[string]progress  // of the zones that go to it in pieces, as it said last
	arriving map[string]*arriving // the zones that come from it in pieces
}

func (s *Share) peer(id cluster.NodeID) *peer {
	p, ok := s.peers[id]
	if !ok {
		p = &peer{arriving: map[string]*arriving{}}
		s.peers[id] = p
	}
	return p
}

// Run exchanges the state with the other servers and applies what arrives, until ctx is done.
func (s *Share) Run(ctx context.Context) {
	var exchanges sync.WaitGroup
	defer exchanges.Wait()
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	for {
		s.refreshMember()
		s.startExchanges(ctx, &exchanges)
		// Like the changes of the API, one in progress finishes at a stop.
		if err := s.apply(context.WithoutCancel(ctx)); err != nil {
			slog.Warn("cannot apply the changes of the cluster", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.kick:
		}
	}
}

// startExchanges begins an exchange with each other server that has none running.
func (s *Share) startExchanges(ctx context.Context, running *sync.WaitGroup) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node == nil || s.node.State.Removed(s.kept.ID) {
		return
	}
	for id, member := range s.node.State.Members() {
		if id == s.kept.ID {
			continue
		}
		p := s.peer(id)
		if p.busy {
			p.again = true
			continue
		}
		p.busy = true
		running.Go(func() { s.exchanges(ctx, id, member) })
	}
}

// exchanges runs exchanges with one server until nothing is left to tell it.
func (s *Share) exchanges(ctx context.Context, id cluster.NodeID, member cluster.Member) {
	for {
		err := s.exchange(ctx, id, member)
		s.mu.Lock()
		p := s.peer(id)
		if problem := errorText(err); problem != p.problem {
			if err != nil {
				slog.Warn("cannot sync", "server", member.Name, "error", err)
			}
			p.problem = problem
		}
		done := !p.again || err != nil || ctx.Err() != nil
		p.busy, p.again = !done, false
		s.mu.Unlock()
		if done {
			return
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// exchange sends the other server what it lacks and takes what it sends back, until both have
// the same.
func (s *Share) exchange(ctx context.Context, id cluster.NodeID, member cluster.Member) error {
	for range maxRounds {
		box, req, err := s.request(id, member)
		if err != nil {
			return err
		}
		answer, err := s.Courier.Do(ctx, req)
		if err != nil {
			return err
		}
		more, err := s.take(id, member, box, answer)
		if err != nil || !more {
			return err
		}
	}
	return nil
}

// request returns a sync message for a server, and its box.
func (s *Share) request(
	id cluster.NodeID, member cluster.Member,
) ([]byte, courier.Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node == nil {
		return nil, courier.Request{}, fmt.Errorf("this server has left the cluster")
	}
	p := s.peer(id)
	msg := message{Kind: syncKind, To: id, Digest: s.node.State.Digest(), Has: p.progress()}
	if p.digest != nil {
		msg.State, msg.Piece, msg.More = batch(s.node.State.Lacking(p.digest), p.has)
	}
	return s.post(member, msg)
}

// post returns the request that sends msg, a sync, to member, and the box in it. The caller
// holds mu.
func (s *Share) post(member cluster.Member, msg message) ([]byte, courier.Request, error) {
	req := courier.Request{URL: member.URL + syncPath, Cert: member.Cert}
	box, err := s.seal(member.Key, msg)
	if err != nil {
		return nil, req, err
	}
	if req.Ticket, err = s.ticket(member.Key, msg.To); err != nil {
		return nil, req, err
	}
	req.Body, err = json.Marshal(envelope{From: s.kept.ID, Box: box})
	return box, req, err
}

// ticket shows the server to, which has key, who sends. It is small and sealed, so that the
// server can check it before it reads the rest.
func (s *Share) ticket(key []byte, to cluster.NodeID) (string, error) {
	box, err := s.seal(key, message{Kind: ticketKind, To: to})
	if err != nil {
		return "", err
	}
	return string(s.kept.ID) + " " + base64.RawURLEncoding.EncodeToString(box), nil
}

// seal fills in who sends msg and when, and seals it for the holder of key.
func (s *Share) seal(key []byte, msg message) ([]byte, error) {
	msg.Version, msg.From, msg.Sent = protocol, s.kept.ID, time.Now()
	if msg.Piece != nil {
		msg.Version = piecesProtocol
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	return s.kept.Keys.Seal(key, data)
}

// take reads the answer to the message in box, and reports whether there is more to do.
func (s *Share) take(
	id cluster.NodeID, member cluster.Member, box, body []byte,
) (bool, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return false, fmt.Errorf("%s sends no answer of bindhole: %w", member.Name, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.node == nil {
		return false, nil
	}
	msg, err := s.open(member.Key, env.Box, answerKind, id)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(msg.Reply, box[:nonceSize]) {
		return false, fmt.Errorf("%s answers another message", member.Name)
	}
	p := s.peer(id)
	if s.takeIn(p, msg) {
		if err := s.save(); err != nil {
			return false, err
		}
		s.wake()
	}
	p.digest, p.has, p.contact = msg.Digest, msg.Has, time.Now()
	lacking := s.node.State.Lacking(msg.Digest)
	return msg.More || lacking.Global != nil || len(lacking.Zones) > 0, nil
}

const nonceSize = 24 // at the start of a box

// open reads a box from the server id, and checks that it is meant for this server now.
func (s *Share) open(key, box []byte, kind string, id cluster.NodeID) (message, error) {
	plain, err := s.kept.Keys.Open(key, box)
	if err != nil {
		return message{}, err
	}
	var msg message
	if err := json.Unmarshal(plain, &msg); err != nil {
		return message{}, fmt.Errorf("read a message of the cluster: %w", err)
	}
	if err := checkProtocol(msg.Version, piecesProtocol); err != nil {
		return message{}, err
	}
	if msg.Kind != kind || msg.From != id || msg.To != s.kept.ID {
		return message{}, fmt.Errorf("the message is not meant for this")
	}
	return msg, checkClock(msg.Sent)
}

// checkProtocol refuses what a newer bindhole sends, as this one could take it wrong. newest
// is the last version that it takes.
func checkProtocol(version, newest int) error {
	if version > newest {
		return errors.New(
			"the servers run different versions of bindhole: run bindhole update on all")
	}
	return nil
}

func checkClock(sent time.Time) error {
	if skew := time.Since(sent).Abs(); skew > maxSkew {
		return fmt.Errorf("the clocks of the two servers differ by %s: both need NTP",
			skew.Round(time.Second))
	}
	return nil
}

// takeIn merges what the message of the peer p has: whole zones, and a zone that its pieces
// have now made whole. It reports whether there was anything.
func (s *Share) takeIn(p *peer, msg message) bool {
	merged := s.merge(msg.State)
	if msg.Piece == nil {
		return merged
	}
	space, whole := p.add(msg.Piece)
	if !whole {
		return merged
	}
	s.node.Merge(cluster.State{Zones: map[string]*cluster.Space{msg.Piece.Zone: space}})
	return true
}

// merge adds what another server sent, and reports whether there was anything.
func (s *Share) merge(remote cluster.State) bool {
	maps.DeleteFunc(remote.Zones, func(_ string, space *cluster.Space) bool { return space == nil })
	if remote.Global == nil && len(remote.Zones) == 0 {
		return false
	}
	s.node.Merge(remote)
	return true
}

// ExpectSync refuses a sync unless its ticket shows that a server of the cluster sends it. The
// API asks before it reads the message, so that nobody else can keep it busy with slow ones.
func (s *Share) ExpectSync(ticket string) error {
	from, text, _ := strings.Cut(ticket, " ")
	box, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return refuse(Refused, "This is no message of a cluster.")
	}
	id := cluster.NodeID(from)
	s.mu.Lock()
	defer s.mu.Unlock()
	member, err := s.memberCalled(id)
	if err != nil {
		return err
	}
	if _, err := s.open(member.Key, box, ticketKind, id); err != nil {
		return refuse(Refused, "%v", err)
	}
	return nil
}

// AnswerSync answers the sync of another server with what that one lacks.
func (s *Share) AnswerSync(body []byte) ([]byte, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, refuse(Refused, "This is no message of a cluster.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	member, err := s.memberCalled(env.From)
	if err != nil {
		return nil, err
	}
	msg, err := s.open(member.Key, env.Box, syncKind, env.From)
	if err != nil {
		return nil, refuse(Refused, "%v", err)
	}
	p := s.peer(env.From)
	merged := s.takeIn(p, msg)
	p.digest, p.has, p.contact, p.problem = msg.Digest, msg.Has, time.Now(), ""
	answer := message{Kind: answerKind, To: env.From, Reply: env.Box[:nonceSize],
		Digest: s.node.State.Digest(), Has: p.progress()}
	answer.State, answer.Piece, answer.More = batch(s.node.State.Lacking(msg.Digest), p.has)
	if merged {
		if err := s.save(); err != nil {
			return nil, err
		}
		s.wake()
	}
	box, err := s.seal(member.Key, answer)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{Box: box})
}

func (s *Share) memberCalled(id cluster.NodeID) (cluster.Member, error) {
	if s.node == nil {
		return cluster.Member{}, refuse(Refused, "This server is in no cluster.")
	}
	// Its changes are no longer the cluster's.
	if s.node.State.Removed(s.kept.ID) {
		return cluster.Member{}, refuse(Refused, "This server has been removed from the cluster.")
	}
	if s.node.State.Removed(id) {
		return cluster.Member{}, refuse(Refused, "That server has been removed from the cluster.")
	}
	member, ok := s.node.State.Members()[id]
	if !ok {
		return cluster.Member{}, refuse(Refused, "That server is not in this cluster.")
	}
	return member, nil
}

// refuse is an answer to show the user, as bind refuses a request.
func refuse(key, format string, args ...any) error {
	return &refusal.Error{Key: key, Message: fmt.Sprintf(format, args...)}
}
