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

// takePlaces has strangers of different networks wait, until no other one may.
func takePlaces(t *testing.T, l *LoginLimiter) (done []func()) {
	t.Helper()
	for i := range maxWaiting {
		free, ok := l.Admit(netip.AddrFrom4([4]byte{10, 0, byte(i), 1}))
		if !ok {
			t.Fatalf("no place for client %d of %d", i+1, maxWaiting)
		}
		done = append(done, free)
	}
	return done
}

func admitted(l *LoginLimiter, address string) bool {
	_, ok := l.Admit(netip.MustParseAddr(address))
	return ok
}

func TestOnlySoManyWait(t *testing.T) {
	var l LoginLimiter
	done := takePlaces(t, &l)
	for _, address := range []string{"192.0.2.1", "2001:db8:1::1"} {
		if admitted(&l, address) {
			t.Errorf("%s got a place, though all are taken", address)
		}
	}
	// This server has one all the same, but only one, whichever of its addresses is used.
	if !admitted(&l, "127.0.0.1") {
		t.Error("this server got no place")
	}
	if admitted(&l, "127.0.0.2") || admitted(&l, "::1") {
		t.Error("this server got a second place")
	}
	done[0]()
	done[1]()
	if !admitted(&l, "192.0.2.1") {
		t.Error("no place, though one is free")
	}
}

func TestOneWaitsPerNetwork(t *testing.T) {
	for _, tc := range []struct{ first, second string }{
		{"192.0.2.1", "192.0.2.200"},
		{"2001:db8:1::1", "2001:db8:1:ff00::1"}, // one /48 has many /64
	} {
		var l LoginLimiter
		free, ok := l.Admit(netip.MustParseAddr(tc.first))
		if !ok || admitted(&l, tc.second) {
			t.Errorf("%s and %s waited at once", tc.first, tc.second)
		}
		free()
		if !admitted(&l, tc.second) {
			t.Errorf("%s got no place after %s was done", tc.second, tc.first)
		}
	}
}

func TestTrustedClientsNeedNoPlace(t *testing.T) {
	var l LoginLimiter
	takePlaces(t, &l)
	known := netip.MustParseAddr("2001:db8:1::1")
	l.Trust(known)
	// Also another address of the same /64, and more than once at a time.
	if !admitted(&l, "2001:db8:1::2") || !admitted(&l, "2001:db8:1::2") {
		t.Fatal("a trusted client got no place")
	}
	for i := range maxTrusted {
		l.Trust(netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}))
		l.Trust(netip.AddrFrom4([4]byte{203, 0, 113, byte(i)})) // counts once
	}
	if admitted(&l, known.String()) {
		t.Error("the oldest of too many is still trusted")
	}
	if !admitted(&l, "203.0.113.0") {
		t.Error("the oldest that fits is not trusted")
	}
}
