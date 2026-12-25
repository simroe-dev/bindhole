package statedir

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"
)

// Need is what named still has to do before it uses all changes.
type Need string

const (
	NeedsNothing  Need = ""
	NeedsReconfig Need = "reconfig" // faster than a reload, but known zones stay as they are
	NeedsReload   Need = "reload"
)

// Pending remembers changes that named does not use yet, for all who log in.
type Pending struct {
	path string // "" keeps them only in memory

	mu   sync.Mutex
	last map[Need]time.Time // the last change that needs this
}

// NewPending returns what the file at path says, so that a restart of bindholed forgets
// nothing.
func NewPending(path string) *Pending {
	p := &Pending{path: path}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &p.last) // without it, only a reminder is missing
	}
	return p
}

// Add notes a change.
func (p *Pending) Add(need Need) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = map[Need]time.Time{}
	}
	p.last[need] = time.Now()
	return p.save()
}

// Done notes that named did this. It need not have seen changes after start.
func (p *Pending) Done(done Need, start time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	before := len(p.last)
	for need, changed := range p.last {
		if (done == NeedsReload || need == done) && !changed.After(start) {
			delete(p.last, need)
		}
	}
	if len(p.last) == before {
		return nil
	}
	return p.save()
}

// Has reports whether a change still waits for need. When it boots, named reads everything.
func (p *Pending) Has(need Need, boot time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	changed, ok := p.last[need]
	return ok && !boot.After(changed)
}

// Get returns what is still to do. When it boots, named reads everything.
func (p *Pending) Get(boot time.Time) Need {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, need := range []Need{NeedsReload, NeedsReconfig} {
		if changed, ok := p.last[need]; ok && !boot.After(changed) {
			return need
		}
	}
	return NeedsNothing
}

func (p *Pending) save() error {
	if p.path == "" {
		return nil
	}
	if len(p.last) > 0 {
		if err := WriteJSON(p.path, p.last); err != nil {
			return fmt.Errorf("note a change that named does not use yet: %w", err)
		}
		return nil
	}
	if err := os.Remove(p.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
