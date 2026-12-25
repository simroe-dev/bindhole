package namedconf

import (
	"net/netip"
)

var loopback4 = netip.AddrFrom4([4]byte{127, 0, 0, 1})

// LocalAddress is where named takes queries from this server. If named.conf
// does not tell, it is the usual one, and a query shows whether that works.
func (c *Conf) LocalAddress() netip.AddrPort {
	usual := netip.AddrPortFrom(loopback4, 53)
	root, err := loadConf(c.Path)
	if err != nil {
		return usual
	}
	f, block, err := root.options()
	if err != nil {
		return usual
	}
	values := f.readOptions(block).Values
	if addr, ok := listenAddress(values["listen-on"], loopback4); ok {
		return addr
	}
	if addr, ok := listenAddress(values["listen-on-v6"], netip.IPv6Loopback()); ok {
		return addr
	}
	return usual
}

// listenAddress picks from a listen-on value an address that this server can
// reach. Without such an option, named listens on all addresses.
func listenAddress(value any, loopback netip.Addr) (netip.AddrPort, bool) {
	listen, set := value.(Listen)
	if !set {
		return netip.AddrPortFrom(loopback, 53), true
	}
	port := uint16(53)
	if listen.Port != nil {
		port = *listen.Port
	}
	for _, element := range listen.Addresses {
		if addr, ok := reachable(element, loopback); ok {
			return netip.AddrPortFrom(addr, port), true
		}
	}
	return netip.AddrPort{}, false
}

// reachable says which address a server can ask for an element of an address
// list. Names of ACLs and negated elements do not say.
func reachable(element string, loopback netip.Addr) (netip.Addr, bool) {
	if element == "any" || element == "localhost" {
		return loopback, true
	}
	if network, err := netip.ParsePrefix(element); err == nil {
		return loopback, network.Contains(loopback)
	}
	addr, err := netip.ParseAddr(element)
	return addr, err == nil && addr.BitLen() == loopback.BitLen()
}
