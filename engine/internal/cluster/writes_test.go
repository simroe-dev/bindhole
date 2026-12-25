package cluster

// Writes of a node that only the tests make. The engine writes zones through Node.Zone, as
// it has seen them.

// CreateZone writes a new zone. Its serials count from base, or from an earlier and higher
// base of the name.
func (n *Node) CreateZone(zone string, base uint32, settings any, sets map[Name]RRSet) {
	n.Zone(zone).Create(base, settings, sets)
}

// DeleteZone writes that a zone is gone.
func (n *Node) DeleteZone(zone string) { n.Zone(zone).Delete() }

// Lock keeps the records of name as they are served now.
func (n *Node) Lock(zone string, name Name, comment string) {
	var set *RRSet
	if served, ok := n.space(zone).Zone().Sets[name]; ok {
		set = &served
	}
	n.Zone(zone).Lock(name, comment, set)
}

// Unlock allows changes of the records of name again.
func (n *Node) Unlock(zone string, name Name) { n.Zone(zone).Unlock(name) }
