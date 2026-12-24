package auth

import (
	"crypto/rand"
	"sync"
	"time"
)

// MaxSessionAge ends even a session in constant use, such as by a dashboard
// left open.
const MaxSessionAge = 24 * time.Hour

// Session is the login of one browser.
type Session struct {
	ID      string // secret, travels in the cookie
	CSRF    string // secret, the browser repeats it in a header
	Role    Role
	Expires time.Time
	started time.Time
}

// Sessions keeps the sessions in memory, so a restart of bindholed ends them.
type Sessions struct {
	timeout time.Duration
	mu      sync.Mutex
	byID    map[string]Session
}

// NewSessions returns an empty store, whose sessions expire after timeout
// without use.
func NewSessions(timeout time.Duration) *Sessions {
	return &Sessions{timeout: timeout, byID: make(map[string]Session)}
}

// Start creates the session of a new login.
func (s *Sessions) Start(role Role) Session {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, old := range s.byID {
		if !now.Before(old.Expires) {
			delete(s.byID, id)
		}
	}
	return s.renew(Session{ID: rand.Text(), CSRF: rand.Text(), Role: role, started: now}, now)
}

// Use returns a live session and restarts its idle timeout.
func (s *Sessions) Use(id string) (Session, bool) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byID[id]
	if !ok || !now.Before(sess.Expires) {
		return Session{}, false
	}
	return s.renew(sess, now), true
}

// Peek returns a live session as it is, for requests that nobody is behind, such as those of a
// dashboard left open.
func (s *Sessions) Peek(id string) (Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byID[id]
	return sess, ok && time.Now().Before(sess.Expires)
}

func (s *Sessions) renew(sess Session, now time.Time) Session {
	sess.Expires = now.Add(s.timeout)
	if end := sess.started.Add(MaxSessionAge); sess.Expires.After(end) {
		sess.Expires = end
	}
	s.byID[sess.ID] = sess
	return sess
}

// End logs one browser out.
func (s *Sessions) End(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, id)
}

// EndAll logs every browser out, as after a password change.
func (s *Sessions) EndAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.byID)
}
