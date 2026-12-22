package api

import (
	"net"
	"net/netip"
	"slices"
	"strings"
)

// Names that no one can register in public DNS.
var localSuffixes = []string{".localhost", ".local", ".home.arpa", ".internal"}

// knownHost stops DNS rebinding: a website that points its own name at this
// server could else try passwords through the browser of someone on the LAN.
func (s *server) knownHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if host != "" && !strings.Contains(host, ".") {
		return true
	}
	local := func(suffix string) bool { return strings.HasSuffix(host, suffix) }
	same := func(name string) bool { return strings.EqualFold(host, strings.TrimSuffix(name, ".")) }
	return slices.ContainsFunc(localSuffixes, local) || slices.ContainsFunc(s.hosts, same)
}
