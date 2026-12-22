package auth

import (
	"crypto/rand"
	"sync"
	"time"
)

// MaxSessionAge ends a session even if it is in constant use, for example by a
// dashboard that stays open in a browser tab.
const MaxSessionAge = 24 * time.Hour

// Session is the login of one browser.
type Session struct {
	ID      string // secret, travels in the cookie
	CSRF    string // secret, the browser repeats it in a header
	Expires time.Time
	started time.Time
}

// Sessions keeps the sessions in memory, so a restart of bindholed ends them.
type Sessions struct {
	timeout time.Duration
	mu      sync.Mutex
	byID    map[string]Session
}

// NewSessions returns an empty store. A session expires when it has not been
// used for the given time.
func NewSessions(timeout time.Duration) *Sessions {
	return &Sessions{timeout: timeout, byID: make(map[string]Session)}
}

// Start creates a session.
func (s *Sessions) Start() Session {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, old := range s.byID {
		if !now.Before(old.Expires) {
			delete(s.byID, id)
		}
	}
	return s.renew(Session{ID: rand.Text(), CSRF: rand.Text(), started: now}, now)
}

// Use returns the session with the given ID and restarts its timeout. It
// reports false if there is none or it has expired.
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

func (s *Sessions) renew(sess Session, now time.Time) Session {
	sess.Expires = now.Add(s.timeout)
	if end := sess.started.Add(MaxSessionAge); sess.Expires.After(end) {
		sess.Expires = end
	}
	s.byID[sess.ID] = sess
	return sess
}

// End removes one session.
func (s *Sessions) End(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, id)
}

// EndAll removes every session.
func (s *Sessions) EndAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.byID)
}
