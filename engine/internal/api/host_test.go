package api

import (
	"testing"
)

func TestKnownHost(t *testing.T) {
	s := newGate(Options{Hosts: []string{"ns1", "NS1.Example.com.", "dns.example.net"}})
	for _, host := range []string{
		"192.0.2.1", "192.0.2.1:8087", "[2001:db8::1]:8087", "[::1]", "localhost:8087", "ns2",
		"ui.localhost", "ns1.local:8087", "ns1.home.arpa", "bind.internal",
		"ns1.example.com", "ns1.example.com.:8087", "DNS.example.net",
	} {
		if !s.knownHost(host) {
			t.Errorf("%q is refused", host)
		}
	}
	for _, host := range []string{
		"", ":8087", "evil.example", "evil.example:8087", "ns1.example.com.evil.example",
		"192.0.2.1.evil.example", "localhost.evil.example", "evil-localhost.com",
	} {
		if s.knownHost(host) {
			t.Errorf("%q is accepted", host)
		}
	}
}

func TestLoginNeedsKnownHost(t *testing.T) {
	o := options(t)
	o.Hosts = []string{"ns1.example.com"}
	c := newClient(t, serve(t, o))
	body := `{"password":"` + testPassword + `"}`
	res := c.expect(403, "unknown_host", "POST", "/api/auth", body, "Host", "evil.example:8087")
	if res.header.Get("Set-Cookie") != "" {
		t.Error("a refused login sets a cookie")
	}
	c.expect(200, "", "POST", "/api/auth", body, "Host", "ns1.example.com:8087")
}
