package cluster

import (
	"strings"
)

// replacedKey marks a conflict of a zone that a server had before it joined.
const replacedKey = "replaced"

// The keys of the servers in Global.
const (
	memberPrefix  = "member "
	removedPrefix = "removed " // and then the server can never come back
)

// Member is a server of the cluster.
type Member struct {
	Name string `json:"name"`           // for people
	URL  string `json:"url"`            // where the others reach it
	Key  []byte `json:"key"`            // its public key, for sealed messages
	Cert []byte `json:"cert,omitempty"` // of its TLS certificate, see seal.CertHash
}

// SetMember writes a server of the cluster.
func (n *Node) SetMember(id NodeID, m Member) { n.SetGlobal(memberPrefix+string(id), m) }

// RemoveMember takes a server out for good: its ID never comes back.
func (n *Node) RemoveMember(id NodeID) { n.SetGlobal(removedPrefix+string(id), true) }

// Removed reports whether the server was taken out.
func (s State) Removed(id NodeID) bool {
	// Any value: nobody can write a server back in.
	_, ok := s.Global.Registers[removedPrefix+string(id)]
	return ok
}

// MemberName is the name of a server, also of one that was removed.
func (s State) MemberName(id NodeID) string {
	m, _ := decode[Member](s.Global.Registers[memberPrefix+string(id)])
	return m.Name
}

// Members are the servers of the cluster.
func (s State) Members() map[NodeID]Member {
	members := map[NodeID]Member{}
	for key, r := range s.Global.Registers {
		id, ok := strings.CutPrefix(key, memberPrefix)
		if !ok || s.Removed(NodeID(id)) {
			continue
		}
		if m, ok := decode[Member](r); ok {
			members[NodeID(id)] = m
		}
	}
	return members
}
