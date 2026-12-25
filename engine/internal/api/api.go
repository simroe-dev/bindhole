// Package api is the REST API under /api/. The handlers are in one file per
// area.
package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/share"
	"bindhole/engine/internal/statedir"
	"bindhole/engine/internal/statschannel"
)

// Named controls the BIND server. program.Rndc and program.Service implement it
// together.
type Named interface {
	Status(context.Context) (program.Status, error)
	Reload(context.Context) error
	Reconfig(context.Context) error
	Restart(context.Context) error
	SetQueryLog(context.Context, program.QueryLog) error
}

// Sharer publishes what this server changes to the other servers of its cluster. share.Share
// implements it.
type Sharer interface {
	Applied(ctx context.Context, done statedir.Need, start time.Time) error
	Locks(zone string) error
	Defaults(bind.ZoneDefaults) error
	Password(auth.Role) error // as this server has it now
}

// alone is the Sharer of a server without a cluster.
type alone struct{}

func (alone) Applied(context.Context, statedir.Need, time.Time) error { return nil }
func (alone) Locks(string) error                                      { return nil }
func (alone) Defaults(bind.ZoneDefaults) error                        { return nil }
func (alone) Password(auth.Role) error                                { return nil }

// warnUnshared warns if a change has not reached the cluster.
func warnUnshared(what string, err error) {
	if err != nil {
		slog.Warn("cannot publish to the cluster", "what", what, "error", err)
	}
}

// Options is what the API needs from the rest of bindholed.
type Options struct {
	Version        string
	Named          Named
	Conf           *namedconf.Conf
	Zones          *bind.Zones
	Journal        querylog.Journal      // has the query log
	Traffic        *statschannel.Traffic // the query counts of the last day
	Pending        *statedir.Pending     // changes that named does not use yet
	StatisticsPort uint16                // for the statistics channel that bindhole adds
	Dig            program.Dig           // asks named what it answers
	Share          Sharer                // nil without a cluster
	Cluster        Cluster               // for the routes of a cluster; nil without any

	Token          string    // the API token of the CLI
	RemoteToken    bool      // the token also works from other hosts
	Password       auth.Hash // the web password, if one is set
	ViewerPassword auth.Hash // for a login that changes nothing, if one is set
	// SavePassword makes a new password permanent.
	SavePassword   func(context.Context, auth.Role, auth.Hash) error
	SessionTimeout time.Duration
	Hosts          []string       // the server's names, which logins may use
	Proxies        []netip.Prefix // whom to believe who the client is
}

// handlers answer requests that are allowed. They do not know who may ask what.
type handlers struct {
	version        string
	named          Named
	conf           *namedconf.Conf
	zones          *bind.Zones
	journal        querylog.Journal
	traffic        *statschannel.Traffic
	pending        *statedir.Pending
	dig            program.Dig
	statisticsPort uint16
	share          Sharer
	cluster        Cluster
	// defaultsMu is held for a change of the defaults for new zones.
	defaultsMu sync.Mutex
}

func newHandlers(o Options) *handlers {
	return &handlers{
		version:        o.Version,
		named:          o.Named,
		conf:           o.Conf,
		zones:          o.Zones,
		journal:        o.Journal,
		traffic:        o.Traffic,
		pending:        o.Pending,
		dig:            o.Dig,
		statisticsPort: o.StatisticsPort,
		share:          cmp.Or[Sharer](o.Share, alone{}),
		cluster:        o.Cluster,
	}
}

// changed notes what named has to do before it uses a change.
func (s *handlers) changed(need statedir.Need) {
	if err := s.pending.Add(need); err != nil {
		slog.Warn("cannot remind of a change", "error", err)
	}
}

// did notes that named has done something, which began at start.
func (s *handlers) did(need statedir.Need, start time.Time) {
	if err := s.pending.Done(need, start); err != nil {
		slog.Warn("cannot forget a change that named uses now", "error", err)
	}
}

// server is the API: the gate decides what gets to the handlers.
type server struct {
	*handlers
	*gate
	mux       http.ServeMux
	peerLimit auth.LoginLimiter // of other servers whose messages are refused
	peering   chan struct{}     // one for each message of another server being read
}

// access says who may use a route.
type access int

const (
	anyone access = iota
	viewer        // every browser session, or the API token
	admin         // the session of an admin, or the API token
)

type route struct {
	pattern string
	access  access
	handler http.HandlerFunc
}

func (s *server) routes() []route {
	return []route{
		{"POST /api/auth", anyone, s.login},
		{"DELETE /api/auth", viewer, s.logout},
		{"GET /api/auth/session", anyone, s.getSession},
		{"PUT /api/auth/password", admin, s.setPassword},
		{"GET /api/info", viewer, s.info},
		{"GET /api/zones", viewer, s.listZones},
		{"POST /api/zones", admin, s.createZone},
		{"GET /api/zone-defaults", viewer, s.getZoneDefaults},
		{"PUT /api/zone-defaults", admin, s.setZoneDefaults},
		{"GET /api/zones/{zone}", viewer, s.getZone},
		{"PUT /api/zones/{zone}", admin, s.updateZone},
		{"DELETE /api/zones/{zone}", admin, s.deleteZone},
		{"GET /api/zones/{zone}/file", viewer, s.exportZone},
		{"GET /api/zones/{zone}/answer", viewer, s.testRecord},
		{"GET /api/zones/{zone}/locks", viewer, s.listLocks},
		{"POST /api/zones/{zone}/locks", admin, s.lockRecords},
		{"DELETE /api/zones/{zone}/locks", admin, s.unlockRecords},
		{"GET /api/zones/{zone}/history", viewer, s.listVersions},
		{"POST /api/zones/{zone}/history/{version}/restore", admin, s.restoreVersion},
		{"GET /api/deleted-zones", viewer, s.listDeletedZones},
		{"GET /api/zones/{zone}/records", viewer, s.listRecords},
		{"POST /api/zones/{zone}/records", admin, s.createRecord},
		{"POST /api/zones/{zone}/records:batch", admin, s.changeRecords},
		{"PUT /api/zones/{zone}/records/{id}", admin, s.replaceRecord},
		{"DELETE /api/zones/{zone}/records/{id}", admin, s.deleteRecord},
		{"GET /api/statistics", viewer, s.getStatistics},
		{"PUT /api/statistics", admin, s.setStatistics},
		{"GET /api/querylog", viewer, s.getQueryLog},
		{"PUT /api/querylog", admin, s.setQueryLog},
		{"GET /api/config/named", viewer, s.getOptions},
		{"PUT /api/config/named", admin, s.setOptions},
		{"GET /api/bind/status", viewer, s.bindStatus},
		{"POST /api/bind/reload", admin, s.bindReload},
		{"POST /api/bind/reconfig", admin, s.bindReconfig},
		{"POST /api/bind/restart", admin, s.bindRestart},
		{"GET /api/cluster", viewer, s.clusterRoute(s.clusterStatus)},
		{"POST /api/cluster/invite", admin, s.clusterRoute(s.invite)},
		{"POST /api/cluster/membership", admin, s.clusterRoute(s.joinCluster)},
		{"DELETE /api/cluster/membership", admin, s.clusterRoute(s.leaveCluster)},
		{"DELETE /api/cluster/members/{id}", admin, s.clusterRoute(s.removeMember)},
		{"POST /api/cluster/conflicts/{id}/use", admin, s.clusterRoute(s.useConflict)},
		{"DELETE /api/cluster/conflicts/{id}", admin, s.clusterRoute(s.dismissConflict)},
		{"POST /api/cluster/join", anyone, s.clusterRoute(s.peerJoin)},
		{"POST /api/cluster/sync", anyone, s.clusterRoute(s.peerSync)},
	}
}

// New returns the handler for everything under /api/.
func New(o Options) http.Handler {
	return newServer(o)
}

// NewReader answers what bindhole status and bindhole zones list ask, and
// nothing else, without a login. It is for a socket whose permissions decide
// who may ask.
func NewReader(o Options) http.Handler {
	s := newHandlers(o)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/zones", s.listZones)
	return mux
}

func newServer(o Options) *server {
	s := &server{handlers: newHandlers(o), gate: newGate(o), peering: make(chan struct{}, atOnce)}
	if o.Cluster != nil {
		o.Cluster.Attach(s.gate)
	}
	for _, rt := range s.routes() {
		s.mux.HandleFunc(rt.pattern, func(w http.ResponseWriter, r *http.Request) {
			if s.authorize(w, r, rt.access) {
				rt.handler(w, s.noteViewer(r))
			}
		})
	}
	return s
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setHeaders(w)
	if _, pattern := s.mux.Handler(r); pattern == "" {
		w = muxError{w}
	}
	s.mux.ServeHTTP(w, s.behindProxy(r))
}

func setHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// muxError turns the plain-text 404 and 405 answers of http.ServeMux into the
// error format of the API.
type muxError struct{ http.ResponseWriter }

func (m muxError) WriteHeader(status int) {
	key, message := "not_found", "There is no such API path."
	if status == http.StatusMethodNotAllowed {
		key, message = "method_not_allowed", "This API path does not support the request method."
	}
	writeError(m.ResponseWriter, status, key, message)
}

func (m muxError) Write(text []byte) (int, error) { return len(text), nil }

const maxBodySize = 64 * 1024

// readJSON answers the request itself when it returns false.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return readJSONUpTo(w, r, dst, maxBodySize)
}

func readJSONUpTo(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	// Other sites can make a browser post a form or plain text here, but not
	// JSON. knownHost covers those that get a browser to take them for this server.
	if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "not_json", "The request needs the header Content-Type: application/json.")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		if _, err = dec.Token(); err == io.EOF {
			return true
		}
		err = errors.New("more data after the JSON value")
	}
	if tooBig := new(http.MaxBytesError); errors.As(err, &tooBig) {
		writeTooLarge(w)
		return false
	}
	writeError(w, http.StatusBadRequest, "bad_json", "Cannot read the request body: "+err.Error())
	return false
}

func writeTooLarge(w http.ResponseWriter) {
	writeError(w, http.StatusRequestEntityTooLarge, "too_large", "The request body is too large.")
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body) // fails only if the client is gone
}

// writeError sends an error with a key for programs and a message for
// people.
func writeError(w http.ResponseWriter, status int, key, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	type detail struct {
		Key     string `json:"key"`
		Message string `json:"message"`
	}
	writeJSON(w, status, map[string]detail{"error": {key, message}})
}

var errorStatus = map[string]int{
	refusal.InvalidZone:       http.StatusBadRequest,
	refusal.InvalidRecord:     http.StatusBadRequest,
	refusal.InvalidBatch:      http.StatusBadRequest,
	refusal.InvalidOption:     http.StatusBadRequest,
	refusal.ZoneNotFound:      http.StatusNotFound,
	refusal.VersionNotFound:   http.StatusNotFound,
	refusal.RecordNotFound:    http.StatusNotFound,
	refusal.ZoneExists:        http.StatusConflict,
	refusal.ZoneUnsupported:   http.StatusConflict,
	refusal.RecordExists:      http.StatusConflict,
	refusal.RecordReadOnly:    http.StatusConflict,
	refusal.RecordLocked:      http.StatusConflict,
	refusal.Guardrail:         http.StatusConflict,
	refusal.LockExists:        http.StatusConflict,
	refusal.LockNotFound:      http.StatusNotFound,
	refusal.OptionReadOnly:    http.StatusConflict,
	refusal.ConfigUnsupported: http.StatusConflict,
	refusal.Busy:              http.StatusConflict,
	refusal.ZoneRejected:      http.StatusUnprocessableEntity,
	refusal.ConfigRejected:    http.StatusUnprocessableEntity,
	refusal.NoAnswer:          http.StatusBadGateway,
	share.NeedsTLS:            http.StatusConflict,
	share.NotInCluster:        http.StatusConflict,
	share.InCluster:           http.StatusConflict,
	share.BadJoin:             http.StatusBadRequest,
	share.Refused:             http.StatusForbidden,
	share.Unreachable:         http.StatusBadGateway,
	share.NoSuchServer:        http.StatusNotFound,
	share.Unapplied:           http.StatusConflict,
	share.NoSuchConflict:      http.StatusNotFound,
}

func bindError(w http.ResponseWriter, r *http.Request, err error) {
	if refused, ok := errors.AsType[*refusal.Error](err); ok {
		writeError(w, errorStatus[refused.Key], refused.Key, refused.Message)
		return
	}
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "client", clientAddr(r), "error", err)
	// Such reasons name paths of the server, so a viewer gets none of them. Refusals above
	// are shown as they are.
	message := err.Error()
	if r.Context().Value(viewing{}) != nil {
		message = "bindholed could not do this. Its log says why."
	}
	writeError(w, http.StatusInternalServerError, "internal_error", message)
}
