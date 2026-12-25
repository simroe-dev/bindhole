package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"time"
	"unicode/utf8"

	"bindhole/engine/internal/auth"
)

const (
	// Cookies do not distinguish ports, so other web apps on the same host
	// see this one too. The name must not clash with theirs.
	cookieName        = "bindhole_session"
	minPasswordLength = 8
)

func (g *gate) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !g.knownHost(r.Host) {
		slog.Warn("web login under an unknown name", "client", clientAddr(r), "host", r.Host)
		writeError(w, http.StatusForbidden, "unknown_host", fmt.Sprintf(
			"Logins under the name %q are not allowed. Use the IP address of the server, "+
				"or add the name to allowed_hosts in bindhole.conf and restart bindholed.", r.Host))
		return
	}
	g.passwordMu.RLock()
	defer g.passwordMu.RUnlock()
	if !g.passwords[auth.Admin].IsSet() {
		writeError(w, http.StatusForbidden, "no_password",
			"Nobody can log in yet, as there is no web password. Set one on the server: bindhole password")
		return
	}
	client := clientAddr(r)
	done, ok := g.logins.Admit(client)
	if !ok {
		refuseBusy(w)
		return
	}
	defer done()
	if !g.mayTryPassword(w, client) {
		return
	}
	role, ok := g.roleOf(body.Password)
	if !ok {
		slog.Warn("web login failed", "client", client)
		writeError(w, http.StatusUnauthorized, "wrong_password", "The password is wrong.")
		return
	}
	// Only an admin login clears the limit and earns trust. A viewer password must not open
	// the admin one to guessing without end, as the viewer one is shared more widely.
	if role == auth.Admin {
		g.logins.Forget(client)
		g.logins.Trust(client)
	}
	if old, ok := g.session(r); ok {
		g.sessions.End(old.ID)
	}
	sess := g.sessions.Start(role)
	setCookie(w, r, sess.ID, 0)
	slog.Info("web login", "client", client, "role", role)
	writeSession(w, sess)
}

// refuseBusy answers a login that would have to wait behind too many others.
func refuseBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusServiceUnavailable, "busy",
		"bindholed is busy checking other passwords. Try again in a moment.")
}

// roleOf finds the login that a password belongs to.
func (g *gate) roleOf(password string) (auth.Role, bool) {
	for _, role := range []auth.Role{auth.Admin, auth.Viewer} {
		if g.passwords[role].Matches(password) {
			return role, true
		}
	}
	return "", false
}

// mayTryPassword counts a guess, and answers the request itself after too many.
func (g *gate) mayTryPassword(w http.ResponseWriter, client netip.Addr) bool {
	wait := g.logins.Attempt(client)
	if wait <= 0 {
		return true
	}
	seconds := int(math.Ceil(wait.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, http.StatusTooManyRequests, "too_many_attempts",
		fmt.Sprintf("Too many wrong passwords. Try again in %d seconds.", seconds))
	return false
}

func (g *gate) logout(w http.ResponseWriter, r *http.Request) {
	sess, ok := g.session(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "no_session", "There is no browser session to end.")
		return
	}
	g.sessions.End(sess.ID)
	setCookie(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// getSession also gives the UI its CSRF token back after a page load, as
// scripts cannot read the cookie.
func (g *gate) getSession(w http.ResponseWriter, r *http.Request) {
	sess, _ := g.session(r)
	writeSession(w, sess)
}

// passwordInput is a new password. Without one, there is no viewer any more.
type passwordInput struct {
	Password string    `json:"password"`
	Current  string    `json:"current_password"`
	Role     auth.Role `json:"role"`
}

func (in passwordInput) removesViewer() bool { return in.Role == auth.Viewer && in.Password == "" }

// setPassword ends all browser sessions. The API token is enough for it, as it
// sets the first password. A session also needs the current one, or whoever
// finds a browser logged in could lock the admin out.
func (g *gate) setPassword(w http.ResponseWriter, r *http.Request) {
	body := passwordInput{Role: auth.Admin}
	if !readJSON(w, r, &body) || !checkPassword(w, body) {
		return
	}
	if _, withToken := bearerToken(r); !withToken && !g.mayTryPassword(w, clientAddr(r)) {
		return // a token is the right one, or authorize would have refused it
	}
	if !g.changePassword(w, r, body) {
		return
	}
	// Without passwordMu: the cluster may take a moment, and logins must not wait for it.
	warnUnshared("a password", g.sharePassword(body.Role))
	slog.Info("web password changed", "client", clientAddr(r), "role", body.Role)
	w.WriteHeader(http.StatusNoContent)
}

// changePassword saves and takes a new password, and answers the request itself if it cannot.
func (g *gate) changePassword(w http.ResponseWriter, r *http.Request, body passwordInput) bool {
	g.passwordMu.Lock()
	defer g.passwordMu.Unlock()
	if !g.knowsPassword(w, r, body.Current) {
		return false
	}
	var hash auth.Hash
	if !body.removesViewer() {
		if g.isOthers(body) {
			writeError(w, http.StatusBadRequest, "same_password",
				"The admin and the viewer need different passwords, as only these tell them apart.")
			return false
		}
		hash = auth.NewHash(body.Password)
	}
	if err := g.usePassword(r.Context(), body.Role, hash); err != nil {
		slog.Error("cannot save the web password", "error", err)
		writeError(w, http.StatusInternalServerError, "not_saved", "The password is unchanged: "+err.Error())
		return false
	}
	return true
}

// usePassword saves a new password, takes it, and ends all sessions. The caller holds
// passwordMu.
func (g *gate) usePassword(ctx context.Context, role auth.Role, hash auth.Hash) error {
	if err := g.savePassword(context.WithoutCancel(ctx), role, hash); err != nil {
		return err
	}
	g.passwords[role] = hash
	g.sessions.EndAll()
	return nil
}

// Password returns the hash of the web password of a role, for the cluster.
func (g *gate) Password(role auth.Role) auth.Hash {
	g.passwordMu.RLock()
	defer g.passwordMu.RUnlock()
	return g.passwords[role]
}

// SetPassword takes a password that another server of the cluster has set.
func (g *gate) SetPassword(ctx context.Context, role auth.Role, hash auth.Hash) error {
	g.passwordMu.Lock()
	defer g.passwordMu.Unlock()
	return g.usePassword(ctx, role, hash)
}

// checkPassword answers the request itself when it returns false.
func checkPassword(w http.ResponseWriter, in passwordInput) bool {
	if in.Role != auth.Admin && in.Role != auth.Viewer {
		writeError(w, http.StatusBadRequest, "bad_role", `The role must be "admin" or "viewer".`)
		return false
	}
	if !in.removesViewer() && utf8.RuneCountInString(in.Password) < minPasswordLength {
		writeError(w, http.StatusBadRequest, "password_too_short",
			fmt.Sprintf("The password needs at least %d characters.", minPasswordLength))
		return false
	}
	return true
}

// isOthers reports whether the other role has the password already.
func (g *gate) isOthers(in passwordInput) bool {
	for role, hash := range g.passwords {
		if role != in.Role && hash.Matches(in.Password) {
			return true
		}
	}
	return false
}

// knowsPassword answers the request itself when a session comes without the admin's current
// password.
func (g *gate) knowsPassword(w http.ResponseWriter, r *http.Request, current string) bool {
	if _, withToken := bearerToken(r); withToken {
		return true
	}
	client := clientAddr(r)
	if !g.passwords[auth.Admin].Matches(current) {
		slog.Warn("wrong current password for a password change", "client", client)
		writeError(w, http.StatusForbidden, "wrong_password", "The current password is wrong.")
		return false
	}
	g.logins.Forget(client)
	g.logins.Trust(client) // whoever set a new password has to log in again
	return true
}

func (g *gate) session(r *http.Request) (auth.Session, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return auth.Session{}, false
	}
	// Else a dashboard that someone left open would keep the session alive.
	if r.Header.Get("X-Background") != "" {
		return g.sessions.Peek(cookie.Value)
	}
	return g.sessions.Use(cookie.Value)
}

// setCookie deletes the cookie if maxAge is negative. It is Secure only with
// TLS, as a browser would not keep such a cookie from plain HTTP.
func setCookie(w http.ResponseWriter, r *http.Request, id string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    id,
		Path:     "/api/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
}

// writeSession describes a session. The zero value stands for not being
// logged in.
func writeSession(w http.ResponseWriter, sess auth.Session) {
	type session struct {
		Valid    bool      `json:"valid"`
		CSRF     string    `json:"csrf,omitempty"`
		Validity int       `json:"validity,omitempty"` // seconds left without any request
		Role     auth.Role `json:"role,omitempty"`
	}
	var body session
	if sess.ID != "" {
		left := math.Round(time.Until(sess.Expires).Seconds())
		body = session{Valid: true, CSRF: sess.CSRF, Validity: int(left), Role: sess.Role}
	}
	writeJSON(w, http.StatusOK, map[string]session{"session": body})
}
