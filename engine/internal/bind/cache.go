package bind

import (
	"errors"
	"io/fs"
	"sync"
	"syscall"

	"bindhole/engine/internal/refusal"
)

// keptRecords is how many records the parsed zones in a Cache have together at most.
const keptRecords = 100_000

// Cache keeps what reads have made of files, so that it is made once for each version of a
// file, also while many read it at once. Its zero value is empty, and nil keeps nothing.
type Cache struct {
	zones     fileCache[*Zone]
	summaries fileCache[Summary]
	checks    fileCache[[]string] // what named-checkzone says of a zone
	serials   fileCache[uint32]   // of backups

	mu      sync.Mutex
	records int // of the zones that are kept
}

// fileID tells the versions of a file apart.
type fileID struct {
	dev, inode   uint64
	size         int64
	mtime, ctime syscall.Timespec
}

func fileIDOf(info fs.FileInfo) fileID {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return fileID{uint64(st.Dev), st.Ino, st.Size, st.Mtim, st.Ctim}
	}
	return fileID{size: info.Size()}
}

// zoneFile is the file of a zone, as a read has found it.
type zoneFile struct {
	zone string // the name of the zone
	path string // of the file, or of the link to it
	id   fileID
}

func (c *Cache) zone(f zoneFile, load func() (*Zone, error)) (*Zone, error) {
	if c == nil {
		return load()
	}
	return c.zones.get(f.path, f.id, func() (*Zone, error) {
		z, err := load()
		if err == nil {
			c.count(f.path, len(z.records))
		}
		return z, err
	})
}

// count makes room for the parsed zone of the file at path, which has n records. One that is
// too large to keep goes only to those who wait for it.
func (c *Cache) count(path string, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > keptRecords {
		c.zones.forget(path)
		return
	}
	if c.records+n > keptRecords {
		c.zones.forgetAllBut(path)
		c.records = 0
	}
	c.records += n
}

func (c *Cache) summary(f zoneFile, load func() (Summary, error)) (Summary, error) {
	if c == nil {
		return load()
	}
	return c.summaries.get(f.path, f.id, load)
}

func (c *Cache) check(f zoneFile, run func() ([]string, error)) ([]string, error) {
	if c == nil {
		return run()
	}
	return c.checks.get(f.path, f.id, run)
}

func (c *Cache) serial(path string, id fileID, load func() (uint32, error)) (uint32, error) {
	if c == nil {
		return load()
	}
	return c.serials.get(path, id, load)
}

// fileCache keeps what is made of files, by their paths, until they change.
type fileCache[T any] struct {
	mu      sync.Mutex
	entries map[string]cacheEntry[T]
}

type cacheEntry[T any] struct {
	id   fileID
	read func() (T, error)
}

// get returns what load makes of the version of the file at path that id tells. Only one
// caller makes it, and the others wait for it. An error stays only if it is a verdict on the
// file, as other ones can pass.
func (c *fileCache[T]) get(path string, id fileID, load func() (T, error)) (T, error) {
	return c.reader(path, id, func() (T, error) {
		value, err := load()
		if _, refused := errors.AsType[*refusal.Error](err); err != nil && !refused {
			c.forget(path)
		}
		return value, err
	})()
}

// reader returns the reader of one version of a file, which runs load at its first call.
func (c *fileCache[T]) reader(path string, id fileID, load func() (T, error)) func() (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[path]
	if e.read == nil || e.id != id {
		if c.entries == nil {
			c.entries = map[string]cacheEntry[T]{}
		}
		// A panic in load reaches every caller, not only the first one.
		e = cacheEntry[T]{id: id, read: sync.OnceValues(load)}
		c.entries[path] = e
	}
	return e.read
}

func (c *fileCache[T]) forget(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, path)
}

func (c *fileCache[T]) forgetAllBut(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for other := range c.entries {
		if other != path {
			delete(c.entries, other)
		}
	}
}
