package api

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/statedir"
)

// fakeShare notes what the API publishes.
type fakeShare struct {
	calls    []string
	password func() // runs while a password is published, if set
}

func (f *fakeShare) Applied(_ context.Context, done statedir.Need, _ time.Time) error {
	f.calls = append(f.calls, "applied "+string(done))
	return nil
}

func (f *fakeShare) Locks(zone string) error {
	f.calls = append(f.calls, "locks "+zone)
	return nil
}

func (f *fakeShare) Defaults(bind.ZoneDefaults) error {
	f.calls = append(f.calls, "defaults")
	return nil
}

func (f *fakeShare) Password(role auth.Role) error {
	f.calls = append(f.calls, "password "+string(role))
	if f.password != nil {
		f.password()
	}
	return errors.New("the state is full") // the change stays all the same
}

func TestChangesArePublished(t *testing.T) {
	o := options(t)
	share := &fakeShare{}
	o.Share = share
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)

	c.expect(204, "", "POST", "/api/bind/reload", "")
	c.expect(204, "", "POST", "/api/bind/reconfig", "")
	c.expect(204, "", "POST", "/api/bind/restart", "")
	const locks = "/api/zones/example.test/locks"
	c.expect(201, "", "POST", locks, `{"name":"www","type":"A"}`)
	c.expect(204, "", "DELETE", locks+"?name=www&type=A", "")
	c.expect(200, "", "PUT", "/api/zone-defaults", `{"default_ttl":600}`)
	c.expect(204, "", "PUT", "/api/auth/password",
		`{"role":"viewer","password":"only looking","current_password":"`+testPassword+`"}`)
	c.mustLogin(testPassword) // the new password has ended the session
	// The switch of the statistics makes named read named.conf, too.
	c.expect(204, "", "PUT", "/api/statistics", `{"enabled":false}`)
	want := []string{"applied reload", "applied reconfig", "applied reload",
		"locks example.test", "locks example.test", "defaults", "password viewer",
		"applied reconfig"}
	if !slices.Equal(share.calls, want) {
		t.Errorf("published %q, want %q", share.calls, want)
	}
}

func TestFailedApplyPublishesNothing(t *testing.T) {
	o := options(t)
	share := &fakeShare{}
	o.Share = share
	o.Named.(*fakeNamed).err = errors.New("rndc: connection refused")
	c := newClient(t, serve(t, o))
	c.mustLogin(testPassword)
	c.expect(502, "command_failed", "POST", "/api/bind/reload", "")
	if len(share.calls) > 0 {
		t.Errorf("published %q", share.calls)
	}
}

// The cluster can take a moment to take a password. Logins must not wait for that.
func TestLoginWhileAPasswordIsShared(t *testing.T) {
	sharing, proceed := make(chan struct{}), make(chan struct{})
	o := options(t)
	o.Share = &fakeShare{password: func() {
		close(sharing)
		<-proceed
	}}
	srv := serve(t, o)
	changed, loggedIn := make(chan int), make(chan int, 1)
	go func() {
		changed <- newClient(t, srv).send("PUT", "/api/auth/password", `{"password":"battery staple"}`,
			"Authorization", "Bearer "+testToken).status
	}()
	<-sharing
	go func() { loggedIn <- newClient(t, srv).login("battery staple").status }()
	select {
	case status := <-loggedIn:
		if status != 200 {
			t.Errorf("the login: got %d", status)
		}
	case <-time.After(5 * time.Second):
		t.Error("the login waits for the cluster")
	}
	close(proceed)
	if status := <-changed; status != 204 {
		t.Errorf("the change: got %d", status)
	}
}
