package auth

import (
	"net/netip"
	"slices"
	"sync"
	"time"
)

// A client may try loginBurst passwords in a row, then one per loginInterval.
const (
	loginBurst    = 5
	loginInterval = 10 * time.Second
)

// Password checks run one at a time. So only so many may wait for one, and only one of each
// network, or a flood from many addresses could keep all others waiting for good.
const (
	maxWaiting = 8
	maxTrusted = 32 // clients of admin logins that are remembered
)

// LoginLimiter slows down password guessing. The zero value is ready to use.
type LoginLimiter struct {
	mu sync.Mutex
	// rested is when each client has its burst back; unlisted ones have it.
	rested map[netip.Prefix]time.Time
	// waiting has the networks of the checks that wait or run.
	waiting map[netip.Prefix]bool
	// trusted are the clients that admins logged in from, the latest at the end.
	trusted []netip.Prefix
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

// Admit gives client a place to wait for its password check, unless too many wait already.
// done frees it. Trusted clients need none, so that a flood from elsewhere cannot keep an
// admin out.
func (l *LoginLimiter) Admit(client netip.Addr) (done func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.Contains(l.trusted, network(client)) {
		return func() {}, true
	}
	place, places := subnet(client, 24, 48), maxWaiting
	if client.IsLoopback() {
		// This server has a place even when the others are taken, as for an SSH tunnel.
		// Its programs can use many addresses, so there is only one.
		place, places = netip.Prefix{}, maxWaiting+1
	}
	if l.waiting[place] || len(l.waiting) >= places {
		return nil, false
	}
	if l.waiting == nil {
		l.waiting = make(map[netip.Prefix]bool)
	}
	l.waiting[place] = true
	return func() { l.leave(place) }, true
}

func (l *LoginLimiter) leave(place netip.Prefix) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.waiting, place)
}

// Trust lets client log in without a place from now on. Only the latest are remembered.
func (l *LoginLimiter) Trust(client netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	latest := network(client)
	l.trusted = slices.DeleteFunc(l.trusted, func(p netip.Prefix) bool { return p == latest })
	l.trusted = append(l.trusted, latest)
	if len(l.trusted) > maxTrusted {
		l.trusted = slices.Delete(l.trusted, 0, 1)
	}
}

// network groups IPv6 by /64, as one host can use any address in its own.
func network(client netip.Addr) netip.Prefix {
	return subnet(client, 32, 64)
}

func subnet(client netip.Addr, v4Bits, v6Bits int) netip.Prefix {
	bits := v6Bits
	if client.Is4() {
		bits = v4Bits
	}
	prefix, _ := client.Prefix(bits) // fails only for an impossible length
	return prefix
}
