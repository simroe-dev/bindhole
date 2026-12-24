package auth

import (
	"testing"
	"testing/synctest"
	"time"
)

// In a synctest bubble time.Sleep returns at once and moves the clock.

func TestSessionTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSessions(30 * time.Minute)
		sess := s.Start(Admin)
		if left := time.Until(sess.Expires); left != 30*time.Minute {
			t.Errorf("a new session expires in %v", left)
		}
		for range 3 { // each use restarts the timeout
			time.Sleep(29 * time.Minute)
			used, ok := s.Use(sess.ID)
			if !ok {
				t.Fatal("the session expired although it was in use")
			}
			if used.ID != sess.ID || used.CSRF != sess.CSRF {
				t.Error("the session changed its secrets")
			}
		}
		time.Sleep(30 * time.Minute)
		if _, ok := s.Use(sess.ID); ok {
			t.Error("the session is valid after its timeout")
		}
	})
}

func TestSessionMaxAge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSessions(30 * time.Minute)
		started := time.Now()
		sess := s.Start(Admin)
		for {
			time.Sleep(time.Minute)
			if _, ok := s.Use(sess.ID); !ok {
				break
			}
			if time.Since(started) > 2*MaxSessionAge {
				t.Fatal("a session in constant use never ends")
			}
		}
		if age := time.Since(started); age != MaxSessionAge {
			t.Errorf("the session ended after %v, want %v", age, MaxSessionAge)
		}
	})
}

func TestSessionEnd(t *testing.T) {
	s := NewSessions(time.Hour)
	a, b, c := s.Start(Admin), s.Start(Admin), s.Start(Admin)
	if a.ID == b.ID || a.CSRF == b.CSRF || a.ID == a.CSRF {
		t.Error("session secrets repeat")
	}
	valid := func(sess Session) bool {
		_, ok := s.Use(sess.ID)
		return ok
	}
	s.End(a.ID)
	if valid(a) || !valid(b) || !valid(c) {
		t.Error("End must remove one session and keep the others")
	}
	s.EndAll()
	if valid(b) || valid(c) {
		t.Error("EndAll left a session")
	}
	if valid(Session{}) {
		t.Error("the empty ID is valid")
	}
}

func TestExpiredSessionsAreRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSessions(time.Hour)
		for range 10 {
			s.Start(Admin)
		}
		time.Sleep(time.Hour)
		s.Start(Admin)
		if n := len(s.byID); n != 1 {
			t.Errorf("%d sessions in memory, want 1", n)
		}
	})
}
