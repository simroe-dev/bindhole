package auth

import (
	"net/netip"
	"sync"
	"time"
)

// A client may try loginBurst passwords in a row, then one per loginInterval.
const (
	loginBurst    = 5
	loginInterval = 10 * time.Second
)

// LoginLimiter slows down password guessing. The zero value is ready to use.
type LoginLimiter struct {
	mu sync.Mutex
	// rested is when each client has its burst back; unlisted ones have it.
	rested map[netip.Prefix]time.Time
}

// Attempt counts a login attempt and returns the wait, zero to go ahead.
func (l *LoginLimiter) Attempt(client netip.Addr) time.Duration {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for other, rested := range l.rested {
		if !rested.After(now) {
			delete(l.rested, other)
		}
	}
	key := network(client)
	rested, known := l.rested[key]
	if !known {
		rested = now
	}
	if wait := rested.Sub(now) - (loginBurst-1)*loginInterval; wait > 0 {
		return wait
	}
	if l.rested == nil {
		l.rested = make(map[netip.Prefix]time.Time)
	}
	l.rested[key] = rested.Add(loginInterval)
	return 0
}

// Forget gives a client its whole burst back, after a successful login.
func (l *LoginLimiter) Forget(client netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.rested, network(client))
}

// network groups IPv6 by /64, as one host can use any address in its own.
func network(client netip.Addr) netip.Prefix {
	bits := 64
	if client.Is4() {
		bits = 32
	}
	prefix, _ := client.Prefix(bits) // fails only for an impossible length
	return prefix
}
