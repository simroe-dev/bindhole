package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/courier"
	"bindhole/engine/internal/share"
	"bindhole/engine/internal/statedir"
)

// Cluster is this server's part in a cluster. share.Share implements it.
type Cluster interface {
	Attach(share.Logins)
	Status() share.Status
	Waiting() []string
	UseConflict(context.Context, string, *bind.Zones) (statedir.Need, error)
	DismissConflict(string) error
	Invite(ctx context.Context, url string) (string, time.Time, error)
	Join(context.Context, share.JoinRequest) (share.Preview, error)
	Leave(context.Context) error
	Remove(context.Context, cluster.NodeID) error
	ExpectJoin(ticket string) error
	ExpectSync(ticket string) error
	AnswerJoin(body []byte, client netip.Addr) ([]byte, error)
	AnswerSync(body []byte) ([]byte, error)
}

const (
	maxSyncSize = 16 << 20 // of a sync message: it has whole zones, as base64
	atOnce      = 4        // messages of other servers
)

// clusterRoute answers with 404 without a Cluster, as in the tests and in make dev-engine.
func (s *server) clusterRoute(handle http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cluster == nil {
			writeError(w, http.StatusNotFound, "not_found", "There are no clusters here.")
			return
		}
		handle(w, r)
	}
}

func (s *server) clusterStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cluster.Status())
}

func (s *server) invite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.URL == "" {
		body.URL = reachedAt(r.Host)
	}
	join, expires, err := s.cluster.Invite(context.WithoutCancel(r.Context()), body.URL)
	if err != nil {
		bindError(w, r, err)
		return
	}
	slog.Info("invitation to the cluster made", "client", clientAddr(r))
	writeJSON(w, http.StatusOK, map[string]any{"join": join, "expires": expires})
}

// reachedAt is the address that the admin used for this server, or "" if it only names it for
// its own machine.
func reachedAt(host string) string {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	ip, err := netip.ParseAddr(name)
	if name == "" || name == "localhost" || name == "worker" || err == nil && ip.IsLoopback() {
		return ""
	}
	return "https://" + host
}

func (s *server) joinCluster(w http.ResponseWriter, r *http.Request) {
	var body share.JoinRequest
	if !readJSON(w, r, &body) {
		return
	}
	preview, err := s.cluster.Join(context.WithoutCancel(r.Context()), body)
	if err != nil {
		bindError(w, r, err)
		return
	}
	if preview.Joined {
		slog.Info("this server joined a cluster", "client", clientAddr(r))
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) leaveCluster(w http.ResponseWriter, r *http.Request) {
	if err := s.cluster.Leave(context.WithoutCancel(r.Context())); err != nil {
		bindError(w, r, err)
		return
	}
	slog.Info("this server left the cluster", "client", clientAddr(r))
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) removeMember(w http.ResponseWriter, r *http.Request) {
	id := cluster.NodeID(r.PathValue("id"))
	if err := s.cluster.Remove(context.WithoutCancel(r.Context()), id); err != nil {
		bindError(w, r, err)
		return
	}
	slog.Info("server removed from the cluster", "client", clientAddr(r), "id", id)
	w.WriteHeader(http.StatusNoContent)
}

// useConflict serves what a conflict has lost, as a change of this server. The query
// ignore_guardrails=true confirms it, as for other changes of zones.
func (s *server) useConflict(w http.ResponseWriter, r *http.Request) {
	ctx := context.WithoutCancel(r.Context())
	need, err := s.cluster.UseConflict(ctx, r.PathValue("id"), s.zonesFor(r))
	if err != nil {
		bindError(w, r, err)
		return
	}
	if need != statedir.NeedsNothing {
		s.changed(need)
	}
	slog.Info("lost change used instead", "client", clientAddr(r), "id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) dismissConflict(w http.ResponseWriter, r *http.Request) {
	if err := s.cluster.DismissConflict(r.PathValue("id")); err != nil {
		bindError(w, r, err)
		return
	}
	slog.Info("conflict dismissed", "client", clientAddr(r), "id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// peerMessage is how a route takes the message of another server.
type peerMessage struct {
	limit  int64
	expect func(ticket string) error // before the message is read
	answer func(body []byte) ([]byte, error)
}

// peerJoin and peerSync are for other servers, without a login: their sealed messages prove
// who they are.
func (s *server) peerJoin(w http.ResponseWriter, r *http.Request) {
	answer := func(body []byte) ([]byte, error) {
		return s.cluster.AnswerJoin(body, clientAddr(r))
	}
	s.answerPeer(w, r, peerMessage{
		limit:  maxBodySize,
		expect: s.cluster.ExpectJoin,
		answer: answer,
	})
}

func (s *server) peerSync(w http.ResponseWriter, r *http.Request) {
	s.answerPeer(w, r, peerMessage{
		limit:  maxSyncSize,
		expect: s.cluster.ExpectSync,
		answer: s.cluster.AnswerSync,
	})
}

// answerPeer slows down those whose messages are refused. It reads only a few at once, as only
// the whole message can be checked, and only with a fitting ticket, so that others cannot
// hold all of these with slow ones.
func (s *server) answerPeer(w http.ResponseWriter, r *http.Request, message peerMessage) {
	client := clientAddr(r)
	if wait := s.peerLimit.Attempt(client); wait > 0 {
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", "Too many refused messages.")
		return
	}
	if err := message.expect(r.Header.Get(courier.TicketHeader)); err != nil {
		refusePeer(w, r, err)
		return
	}
	select {
	case s.peering <- struct{}{}:
		defer func() { <-s.peering }()
	default:
		writeError(w, http.StatusServiceUnavailable, "busy", "Too many messages at once.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, message.limit))
	if tooBig := new(http.MaxBytesError); errors.As(err, &tooBig) {
		writeTooLarge(w)
		return
	}
	if err != nil {
		return // the client has gone
	}
	out, err := message.answer(body)
	if err != nil {
		refusePeer(w, r, err)
		return
	}
	s.peerLimit.Forget(client)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out) // fails only if the client is gone
}

// refusePeer says why to another server, which like a viewer need not learn what failed
// inside.
func refusePeer(w http.ResponseWriter, r *http.Request, err error) {
	slog.Warn("refused a message of another server", "client", clientAddr(r), "error", err)
	bindError(w, r.WithContext(context.WithValue(r.Context(), viewing{}, true)), err)
}
