package api

import (
	"cmp"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"bindhole/engine/internal/auth"
)

// gate decides who may do what.
type gate struct {
	token       string
	remoteToken bool
	hosts       []string
	proxies     []netip.Prefix
	sessions    *auth.Sessions
	logins      auth.LoginLimiter

	// A login holds passwordMu for reading until it has its session, and a
	// password change holds it for writing. So a login with the old password
	// cannot finish after the change has ended all sessions.
	passwordMu   sync.RWMutex
	passwords    map[auth.Role]auth.Hash
	savePassword func(context.Context, auth.Role, auth.Hash) error
	// sharePassword tells the cluster the password that the server has now.
	sharePassword func(auth.Role) error
}

func newGate(o Options) *gate {
	return &gate{
		token:       o.Token,
		remoteToken: o.RemoteToken,
		hosts:       o.Hosts,
		proxies:     o.Proxies,
		sessions:    auth.NewSessions(o.SessionTimeout),
		passwords: map[auth.Role]auth.Hash{
			auth.Admin:  o.Password,
			auth.Viewer: o.ViewerPassword,
		},
		savePassword:  o.SavePassword,
		sharePassword: cmp.Or[Sharer](o.Share, alone{}).Password,
	}
}

// authorize answers the request itself when it returns false.
func (g *gate) authorize(w http.ResponseWriter, r *http.Request, need access) bool {
	if need == anyone {
		return true
	}
	if token, ok := bearerToken(r); ok {
		return g.authorizeToken(w, r, token)
	}
	sess, ok := g.session(r)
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
	if need == admin && sess.Role != auth.Admin {
		writeError(w, http.StatusForbidden, "viewer",
			"This login can only look. To change something, log in as the admin.")
		return false
	}
	return true
}

func (g *gate) authorizeToken(w http.ResponseWriter, r *http.Request, token string) bool {
	// A token that leaks is then of no use elsewhere. Before the comparison,
	// so that other hosts cannot even try tokens.
	if !g.remoteToken && !fromThisHost(r) {
		slog.Warn("API token from another host", "client", clientAddr(r), "path", r.URL.Path)
		writeError(w, http.StatusForbidden, "token_not_local",
			"The API token only works on this server, unless auth.remote_token is set.")
		return false
	}
	if !sameSecret(token, g.token) {
		slog.Warn("wrong API token", "client", clientAddr(r), "path", r.URL.Path)
		writeError(w, http.StatusUnauthorized, "unauthorized", "The API token is wrong.")
		return false
	}
	return true
}

// viewing marks the requests of a viewer, who is not told why something failed inside.
type viewing struct{}

// noteViewer marks a request of a viewer's session, once it is authorized.
func (g *gate) noteViewer(r *http.Request) *http.Request {
	if _, ok := bearerToken(r); ok {
		return r
	}
	if sess, ok := g.session(r); ok && sess.Role == auth.Viewer {
		return r.WithContext(context.WithValue(r.Context(), viewing{}, true))
	}
	return r
}

// proxied marks requests that came through a proxy.
type proxied struct{}

// These two are the headers of proxies that bindhole reads.
const forwardedFor, forwardedProto = "X-Forwarded-For", "X-Forwarded-Proto"

var proxyHeaders = []string{forwardedFor, forwardedProto, "Forwarded", "X-Real-Ip", "Via"}

// behindProxy finds who sent a request through a proxy. Any client can send such headers, so
// only a trusted proxy can say who that was. But each request with one loses the rights of
// this host, or a proxy here would give them to all its clients.
func (g *gate) behindProxy(r *http.Request) *http.Request {
	sent := func(name string) bool { return r.Header.Get(name) != "" }
	if !slices.ContainsFunc(proxyHeaders, sent) {
		return r
	}
	r = r.WithContext(context.WithValue(r.Context(), proxied{}, true))
	if !g.isProxy(clientAddr(r)) {
		return r
	}
	if r.Header.Get(forwardedProto) == "https" && r.TLS == nil {
		r.TLS = &tls.ConnectionState{} // the browser has it, so its cookie has to be Secure
	}
	// Each proxy appends the address that it sees, so only the end can be trusted.
	list := strings.Split(strings.Join(r.Header.Values(forwardedFor), ","), ",")
	for _, text := range slices.Backward(list) {
		addr, err := netip.ParseAddr(strings.TrimSpace(text))
		if err != nil {
			break
		}
		r.RemoteAddr = netip.AddrPortFrom(addr.Unmap(), 0).String()
		if !g.isProxy(addr.Unmap()) {
			break
		}
	}
	return r
}

func (g *gate) isProxy(addr netip.Addr) bool {
	return slices.ContainsFunc(g.proxies, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// fromThisHost reports whether the client runs on this server. It need not come from a
// loopback address: if listen names one of the server, it can use that.
func fromThisHost(r *http.Request) bool {
	if r.Context().Value(proxied{}) != nil {
		return false
	}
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

// clientAddr is the client, or a proxy that is not trusted.
func clientAddr(r *http.Request) netip.Addr {
	addr, _ := netip.ParseAddrPort(r.RemoteAddr)
	return addr.Addr().Unmap()
}
