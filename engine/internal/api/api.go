// Package api is the REST API under /api/. The handlers are in one file per
// area.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
)

// Named controls the BIND server. bind.Rndc and bind.Service implement it
// together.
type Named interface {
	Status(context.Context) (bind.Status, error)
	Reload(context.Context) error
	Reconfig(context.Context) error
	Restart(context.Context) error
	SetQueryLog(context.Context, bind.QueryLog) error
}

// Options is what the API needs from the rest of bindholed.
type Options struct {
	Version        string
	Named          Named
	Conf           *bind.NamedConf
	Zones          *bind.Zones
	Journal        bind.Journal          // has the query log
	Traffic        *bind.Traffic         // the query counts of the last day
	StatisticsPort uint16                // for the statistics channel that bindhole adds
	Token          string                // the API token of the CLI
	RemoteToken    bool                  // the token also works from other hosts
	Password       auth.Hash             // the web password, if one is set
	SavePassword   func(auth.Hash) error // makes a new password permanent
	SessionTimeout time.Duration
	Hosts          []string // the server's names, which logins may use
	Dig            bind.Dig // asks named what it answers
	// Worker, if set, answers everything but logins, once a request is authorized.
	// Without one, this handler does it all itself.
	Worker http.Handler
}

type server struct {
	version  string
	named    Named
	conf     *bind.NamedConf
	zones    *bind.Zones
	journal  bind.Journal
	traffic  *bind.Traffic
	dig      bind.Dig
	token    string
	hosts    []string
	sessions *auth.Sessions
	logins   auth.LoginLimiter
	mux      http.ServeMux

	statisticsPort uint16
	remoteToken    bool

	// A login holds passwordMu for reading until it has its session, and a
	// password change holds it for writing. So a login with the old password
	// cannot finish after the change has ended all sessions.
	passwordMu   sync.RWMutex
	password     auth.Hash
	savePassword func(auth.Hash) error
}

// access says who may use a route.
type access int

const (
	anyone access = iota
	admin         // a browser session or the API token
)

type route struct {
	pattern string
	access  access
	handler http.HandlerFunc
}

func (s *server) routes() []route { return append(s.loginRoutes(), s.dataRoutes()...) }

// loginRoutes are answered by the process that has the web ports.
func (s *server) loginRoutes() []route {
	return []route{
		{"POST /api/auth", anyone, s.login},
		{"DELETE /api/auth", admin, s.logout},
		{"GET /api/auth/session", anyone, s.getSession},
		{"PUT /api/auth/password", admin, s.setPassword},
	}
}

// dataRoutes are answered by the worker, where there is one.
func (s *server) dataRoutes() []route {
	return []route{
		{"GET /api/info", admin, s.info},
		{"GET /api/zones", admin, s.listZones},
		{"POST /api/zones", admin, s.createZone},
		{"GET /api/zones/{zone}", admin, s.getZone},
		{"PUT /api/zones/{zone}", admin, s.updateZone},
		{"DELETE /api/zones/{zone}", admin, s.deleteZone},
		{"GET /api/zones/{zone}/file", admin, s.exportZone},
		{"GET /api/zones/{zone}/answer", admin, s.testRecord},
		{"GET /api/zones/{zone}/locks", admin, s.listLocks},
		{"POST /api/zones/{zone}/locks", admin, s.lockRecords},
		{"DELETE /api/zones/{zone}/locks", admin, s.unlockRecords},
		{"GET /api/zones/{zone}/history", admin, s.listVersions},
		{"POST /api/zones/{zone}/history/{version}/restore", admin, s.restoreVersion},
		{"GET /api/deleted-zones", admin, s.listDeletedZones},
		{"GET /api/zones/{zone}/records", admin, s.listRecords},
		{"POST /api/zones/{zone}/records", admin, s.createRecord},
		{"POST /api/zones/{zone}/records:batch", admin, s.changeRecords},
		{"PUT /api/zones/{zone}/records/{id}", admin, s.replaceRecord},
		{"DELETE /api/zones/{zone}/records/{id}", admin, s.deleteRecord},
		{"GET /api/statistics", admin, s.getStatistics},
		{"PUT /api/statistics", admin, s.setStatistics},
		{"GET /api/querylog", admin, s.getQueryLog},
		{"PUT /api/querylog", admin, s.setQueryLog},
		{"GET /api/config/named", admin, s.getOptions},
		{"PUT /api/config/named", admin, s.setOptions},
		{"GET /api/bind/status", admin, s.bindStatus},
		{"POST /api/bind/reload", admin, s.bindReload},
		{"POST /api/bind/reconfig", admin, s.bindReconfig},
		{"POST /api/bind/restart", admin, s.bindRestart},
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
	s := newServer(o)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/zones", s.listZones)
	return mux
}

func newServer(o Options) *server {
	s := newState(o)
	for _, rt := range s.loginRoutes() {
		s.handle(rt)
	}
	for _, rt := range s.dataRoutes() {
		if o.Worker != nil {
			rt.handler = o.Worker.ServeHTTP
		}
		s.handle(rt)
	}
	return s
}

func (s *server) handle(rt route) {
	s.mux.HandleFunc(rt.pattern, func(w http.ResponseWriter, r *http.Request) {
		if s.authorize(w, r, rt.access) {
			rt.handler(w, r)
		}
	})
}

// newState is a server that has no routes yet.
func newState(o Options) *server {
	return &server{
		version:        o.Version,
		named:          o.Named,
		conf:           o.Conf,
		zones:          o.Zones,
		journal:        o.Journal,
		traffic:        o.Traffic,
		dig:            o.Dig,
		statisticsPort: o.StatisticsPort,
		token:          o.Token,
		remoteToken:    o.RemoteToken,
		hosts:          o.Hosts,
		sessions:       auth.NewSessions(o.SessionTimeout),
		password:       o.Password,
		savePassword:   o.SavePassword,
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, pattern := s.mux.Handler(r); pattern == "" {
		w = muxError{w}
	}
	s.mux.ServeHTTP(w, r)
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

// authorize answers the request itself when it returns false.
func (s *server) authorize(w http.ResponseWriter, r *http.Request, need access) bool {
	if need == anyone {
		return true
	}
	if token, ok := bearerToken(r); ok {
		// A token that leaks is then of no use elsewhere. Before the comparison,
		// so that other hosts cannot even try tokens.
		if !s.remoteToken && !fromThisHost(r) {
			slog.Warn("API token from another host", "client", clientAddr(r), "path", r.URL.Path)
			writeError(w, http.StatusForbidden, "token_not_local",
				"The API token only works on this server, unless auth.remote_token is set.")
			return false
		}
		if !sameSecret(token, s.token) {
			slog.Warn("wrong API token", "client", clientAddr(r), "path", r.URL.Path)
			writeError(w, http.StatusUnauthorized, "unauthorized", "The API token is wrong.")
			return false
		}
		return true
	}
	sess, ok := s.session(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Log in first, or send the API token.")
		return false
	}
	// A browser adds the cookie to every request, no matter which site caused
	// it. Only the UI itself knows the CSRF token.
	if r.Method != http.MethodGet && r.Method != http.MethodHead &&
		!sameSecret(r.Header.Get("X-CSRF-Token"), sess.CSRF) {
		slog.Warn("missing or wrong CSRF token", "client", clientAddr(r), "path", r.URL.Path)
		writeError(w, http.StatusForbidden, "csrf", "The X-CSRF-Token header is missing or wrong.")
		return false
	}
	return true
}

// fromThisHost reports whether the client runs on this server. The bindhole
// command connects to the address that listen names, which need not be a
// loopback one, so the server's own address counts too.
func fromThisHost(r *http.Request) bool {
	client := clientAddr(r)
	if client.IsLoopback() {
		return true
	}
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	addr, err := netip.ParseAddrPort(local.String())
	return err == nil && addr.Addr().Unmap() == client
}

func bearerToken(r *http.Request) (token string, ok bool) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	return token, strings.EqualFold(scheme, "Bearer")
}

// sameSecret's timing does not reveal how much of a guess was right. Nothing
// matches an empty secret.
func sameSecret(got, secret string) bool {
	return secret != "" && subtle.ConstantTimeCompare([]byte(got), []byte(secret)) == 1
}

// clientAddr ignores headers like X-Forwarded-For, as any client can send them.
func clientAddr(r *http.Request) netip.Addr {
	addr, _ := netip.ParseAddrPort(r.RemoteAddr)
	return addr.Addr().Unmap()
}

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
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "The request body is too large.")
		return false
	}
	writeError(w, http.StatusBadRequest, "bad_json", "Cannot read the request body: "+err.Error())
	return false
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
	bind.InvalidZone:       http.StatusBadRequest,
	bind.InvalidRecord:     http.StatusBadRequest,
	bind.InvalidBatch:      http.StatusBadRequest,
	bind.InvalidOption:     http.StatusBadRequest,
	bind.ZoneNotFound:      http.StatusNotFound,
	bind.VersionNotFound:   http.StatusNotFound,
	bind.RecordNotFound:    http.StatusNotFound,
	bind.ZoneExists:        http.StatusConflict,
	bind.ZoneUnsupported:   http.StatusConflict,
	bind.RecordExists:      http.StatusConflict,
	bind.RecordReadOnly:    http.StatusConflict,
	bind.RecordLocked:      http.StatusConflict,
	bind.LockExists:        http.StatusConflict,
	bind.LockNotFound:      http.StatusNotFound,
	bind.OptionReadOnly:    http.StatusConflict,
	bind.ConfigUnsupported: http.StatusConflict,
	bind.Busy:              http.StatusConflict,
	bind.ZoneRejected:      http.StatusUnprocessableEntity,
	bind.ConfigRejected:    http.StatusUnprocessableEntity,
	bind.NoAnswer:          http.StatusBadGateway,
}

func bindError(w http.ResponseWriter, r *http.Request, err error) {
	if refused, ok := errors.AsType[*bind.Error](err); ok {
		writeError(w, errorStatus[refused.Key], refused.Key, refused.Message)
		return
	}
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "client", clientAddr(r), "error", err)
	writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
}
