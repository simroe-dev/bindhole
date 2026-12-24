package cluster

import (
	"cmp"
	"time"
)

// NodeID names a server of a cluster.
type NodeID string

// Stamp orders the writes of all servers: by the clock, then by server.
type Stamp struct {
	Time  int64  `json:"time"`  // wall clock in ms, or later if a seen write was
	Count uint32 `json:"count"` // orders writes of the same ms
	Node  NodeID `json:"node"`
}

// Compare orders two stamps.
func (s Stamp) Compare(o Stamp) int {
	return cmp.Or(
		cmp.Compare(s.Time, o.Time),
		cmp.Compare(s.Count, o.Count),
		cmp.Compare(s.Node, o.Node),
	)
}

// Clock is the hybrid logical clock of a server: its stamps are later than all it has seen,
// even if its wall clock is behind.
type Clock struct {
	node NodeID
	last Stamp
	now  func() time.Time
}

// NewClock returns the clock of node, which reads the wall time with now.
func NewClock(node NodeID, now func() time.Time) *Clock {
	return &Clock{node: node, now: now}
}

// Next returns a stamp for a new write.
func (c *Clock) Next() Stamp {
	if ms := c.now().UnixMilli(); ms > c.last.Time {
		c.last = Stamp{Time: ms, Node: c.node}
	} else {
		c.last = Stamp{Time: c.last.Time, Count: c.last.Count + 1, Node: c.node}
	}
	return c.last
}

// Observe makes later stamps follow one of another server.
func (c *Clock) Observe(s Stamp) {
	if s.Compare(c.last) > 0 {
		c.last = Stamp{Time: s.Time, Count: s.Count, Node: c.node}
	}
}
