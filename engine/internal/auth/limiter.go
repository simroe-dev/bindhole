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
	// rested holds the time at which a client has its whole burst back.
	// Clients that are not listed have it already.
	rested map[netip.Prefix]time.Time
}

// Attempt counts a login attempt. It returns zero if the attempt may go ahead,
// otherwise the time to wait before the next one.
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

// network returns what counts as one client: an IPv4 address or an IPv6 /64,
// because a single IPv6 host can use any address in its /64.
func network(client netip.Addr) netip.Prefix {
	bits := 64
	if client.Is4() {
		bits = 32
	}
	prefix, _ := client.Prefix(bits) // fails only for an impossible length
	return prefix
}
