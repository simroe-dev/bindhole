package statschannel

import (
	"context"
	"sync"
	"time"
)

// SampleEvery is how often bindholed reads the statistics for the history.
const SampleEvery = 5 * time.Minute

const trafficKept = 24 * time.Hour

// Point is the number of queries in the time up to Time.
type Point struct {
	Time    time.Time `json:"time"`
	Queries uint64    `json:"queries"`
}

// Traffic keeps the queries of the last day, in memory only. named has no
// history of its own, so bindholed makes one from its counters.
type Traffic struct {
	mu      sync.Mutex
	last    *Snapshot // what the next Add measures against
	samples []sample
}

type sample struct {
	time  time.Time
	all   uint64
	zones map[string]uint64 // only those with queries
}

// Add records the queries since the Add before, which the first one cannot know.
func (t *Traffic) Add(now time.Time, s Snapshot) {
	t.mu.Lock()
	defer t.mu.Unlock()
	last := t.last
	t.last = &s
	if last == nil {
		return
	}
	// After a restart of named the counters start again at zero.
	restarted := !s.Since.Equal(last.Since) || s.Queries < last.Queries
	since := func(now, before uint64) uint64 {
		if restarted || now < before {
			return now
		}
		return now - before
	}
	next := sample{time: now, all: since(s.Queries, last.Queries), zones: map[string]uint64{}}
	for name, z := range s.Zones {
		if n := since(z.Queries, last.Zones[name].Queries); n > 0 {
			next.zones[name] = n
		}
	}
	t.samples = append(t.samples, next)
	for t.samples[0].time.Before(now.Add(-trafficKept)) {
		t.samples = t.samples[1:]
	}
}

// Forget makes the next Add start afresh, so that a long gap does not end up in
// one point.
func (t *Traffic) Forget() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = nil
}

// Points returns the history of a zone, or of all queries for "", oldest first.
func (t *Traffic) Points(zone string) []Point {
	t.mu.Lock()
	defer t.mu.Unlock()
	points := make([]Point, len(t.samples))
	for i, s := range t.samples {
		points[i] = Point{Time: s.time, Queries: s.all}
		if zone != "" {
			points[i].Queries = s.zones[zone]
		}
	}
	return points
}

// Run samples what read returns, until ctx is done.
func (t *Traffic) Run(ctx context.Context, read func(context.Context) (Snapshot, error)) {
	tick := time.NewTicker(SampleEvery)
	defer tick.Stop()
	for {
		if s, err := read(ctx); err != nil {
			t.Forget() // statistics are off, or named does not answer
		} else {
			t.Add(time.Now(), s)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
