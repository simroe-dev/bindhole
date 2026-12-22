package auth

import (
	"net/netip"
	"testing"
	"testing/synctest"
	"time"
)

func TestLoginLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l LoginLimiter
		client := netip.MustParseAddr("192.0.2.1")
		for i := range loginBurst {
			if wait := l.Attempt(client); wait != 0 {
				t.Fatalf("attempt %d has to wait %v", i+1, wait)
			}
		}
		if wait := l.Attempt(client); wait != loginInterval {
			t.Fatalf("after the burst the wait is %v, want %v", wait, loginInterval)
		}
		if wait := l.Attempt(netip.MustParseAddr("192.0.2.2")); wait != 0 {
			t.Errorf("another client has to wait %v", wait)
		}

		// A refused attempt does not count, and one interval buys one attempt.
		time.Sleep(loginInterval)
		if wait := l.Attempt(client); wait != 0 {
			t.Errorf("after the interval the wait is %v", wait)
		}
		if wait := l.Attempt(client); wait != loginInterval {
			t.Errorf("the second attempt after the interval waits %v, want %v", wait, loginInterval)
		}

		l.Forget(client)
		for i := range loginBurst {
			if wait := l.Attempt(client); wait != 0 {
				t.Errorf("after Forget, attempt %d has to wait %v", i+1, wait)
			}
		}

		// Clients that have their burst back do not use up memory.
		time.Sleep(loginBurst * loginInterval)
		l.Attempt(netip.MustParseAddr("192.0.2.3"))
		if n := len(l.rested); n != 1 {
			t.Errorf("%d clients in memory, want 1", n)
		}
	})
}

func TestLoginLimiterNetworks(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"192.0.2.1", "192.0.2.1", true},
		{"192.0.2.1", "192.0.2.2", false},
		{"2001:db8:0:1::1", "2001:db8:0:1:ffff::2", true}, // one /64, so probably one host
		{"2001:db8:0:1::1", "2001:db8:0:2::1", false},
		{"fe80::1%eth0", "fe80::1%eth1", true},
	} {
		same := network(netip.MustParseAddr(tc.a)) == network(netip.MustParseAddr(tc.b))
		if same != tc.same {
			t.Errorf("%s and %s count as one client: %v, want %v", tc.a, tc.b, same, tc.same)
		}
	}
}
