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
	// Cookies do not distinguish ports, so a Pi-hole on the same host sees
	// this one too. The name must differ from its "sid".
	cookieName        = "bindhole_session"
	minPasswordLength = 8
)

// login checks the web password and starts a browser session.
func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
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
	setCookie(w, sess.ID, 0)
	slog.Info("web login", "client", client)
	writeSession(w, sess)
}

// mayTryPassword counts an attempt to guess the web password. After too many of
// them, it answers the request and returns false.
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

// logout ends the browser session of the request.
func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "no_session", "There is no browser session to end.")
		return
	}
	s.sessions.End(sess.ID)
	setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// getSession tells the UI whether it is logged in. After a page load this is
// also how it gets the CSRF token back, as scripts cannot read the cookie.
func (s *server) getSession(w http.ResponseWriter, r *http.Request) {
	sess, _ := s.session(r)
	writeSession(w, sess)
}

// setPassword changes the web password and ends all browser sessions.
//
// The API token is enough for that, as it is what sets the first password. A
// session also needs the current password. Otherwise someone who finds a browser
// that is logged in could lock the admin out.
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

// session returns the browser session that the request belongs to.
func (s *server) session(r *http.Request) (auth.Session, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return auth.Session{}, false
	}
	return s.sessions.Use(cookie.Value)
}

// setCookie sends the session cookie, or deletes it if maxAge is negative. It
// cannot be marked Secure, as bindholed speaks plain HTTP.
func setCookie(w http.ResponseWriter, id string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    id,
		Path:     "/api/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// writeSession describes a session the way FTL does. The zero value stands for
// not being logged in.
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
