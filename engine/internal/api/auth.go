package api

import (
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

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !s.knownHost(r.Host) {
		slog.Warn("web login under an unknown name", "client", clientAddr(r), "host", r.Host)
		writeError(w, http.StatusForbidden, "unknown_host", fmt.Sprintf(
			"Logins under the name %q are not allowed. Use the IP address of the server, "+
				"or add the name to allowed_hosts in bindhole.conf and restart bindholed.", r.Host))
		return
	}
	s.passwordMu.RLock()
	defer s.passwordMu.RUnlock()
	if !s.password.IsSet() {
		writeError(w, http.StatusForbidden, "no_password",
			"Nobody can log in yet, as there is no web password. Set one on the server: bindhole password")
		return
	}
	client := clientAddr(r)
	if !s.mayTryPassword(w, client) {
		return
	}
	if !s.password.Matches(body.Password) {
		slog.Warn("web login failed", "client", client)
		writeError(w, http.StatusUnauthorized, "wrong_password", "The password is wrong.")
		return
	}
	s.logins.Forget(client)
	if old, ok := s.session(r); ok {
		s.sessions.End(old.ID)
	}
	sess := s.sessions.Start()
	setCookie(w, r, sess.ID, 0)
	slog.Info("web login", "client", client)
	writeSession(w, sess)
}

// mayTryPassword counts a guess, and answers the request itself after too many.
func (s *server) mayTryPassword(w http.ResponseWriter, client netip.Addr) bool {
	wait := s.logins.Attempt(client)
	if wait <= 0 {
		return true
	}
	seconds := int(math.Ceil(wait.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, http.StatusTooManyRequests, "too_many_attempts",
		fmt.Sprintf("Too many wrong passwords. Try again in %d seconds.", seconds))
	return false
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "no_session", "There is no browser session to end.")
		return
	}
	s.sessions.End(sess.ID)
	setCookie(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// getSession also gives the UI its CSRF token back after a page load, as
// scripts cannot read the cookie.
func (s *server) getSession(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	writeSession(w, sess)
}

// setPassword ends all browser sessions. The API token is enough for it, as it
// sets the first password. A session also needs the current one, or whoever
// finds a browser logged in could lock the admin out.
func (s *server) setPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
		Current  string `json:"current_password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if utf8.RuneCountInString(body.Password) < minPasswordLength {
		writeError(w, http.StatusBadRequest, "password_too_short",
			fmt.Sprintf("The password needs at least %d characters.", minPasswordLength))
		return
	}
	client := clientAddr(r)
	_, withToken := bearerToken(r) // and it is the right one, or authorize would have refused it
	if !withToken && !s.mayTryPassword(w, client) {
		return
	}
	s.passwordMu.Lock()
	defer s.passwordMu.Unlock()
	if !withToken {
		if !s.password.Matches(body.Current) {
			slog.Warn("wrong current password for a password change", "client", client)
			writeError(w, http.StatusForbidden, "wrong_password", "The current password is wrong.")
			return
		}
		s.logins.Forget(client)
	}
	hash := auth.NewHash(body.Password)
	if err := s.savePassword(hash); err != nil {
		slog.Error("cannot save the web password", "error", err)
		writeError(w, http.StatusInternalServerError, "not_saved", "The password is unchanged: "+err.Error())
		return
	}
	s.password = hash
	s.sessions.EndAll()
	slog.Info("web password changed", "client", client)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) session(r *http.Request) (auth.Session, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return auth.Session{}, false
	}
	return s.sessions.Use(cookie.Value)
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
		Valid    bool   `json:"valid"`
		CSRF     string `json:"csrf,omitempty"`
		Validity int    `json:"validity,omitempty"` // seconds left without any request
	}
	var body session
	if sess.ID != "" {
		body = session{true, sess.CSRF, int(math.Round(time.Until(sess.Expires).Seconds()))}
	}
	writeJSON(w, http.StatusOK, map[string]session{"session": body})
}
