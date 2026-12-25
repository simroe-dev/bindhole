// Package statedir keeps what bindhole stores: the locks, the backups of changed files, and
// what named has still to do.
package statedir

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/safefile"
)

// Dir holds the locks and the backups; every change to a file of BIND goes through it.
type Dir struct {
	Path string
	Keep int // the newest backups of each file that stay; 0: all
}

const lockTimeout = 20 * time.Second

// StampLayout dates backup names, in UTC; the history and uninstall.sh --purge rely on it.
const StampLayout = "20060102T150405.000000Z"

// Lock keeps other changes of named.conf by bindhole out meanwhile, from other processes
// too. Whoever also needs LockZone has to take that one first.
func (d Dir) Lock(ctx context.Context) (unlock func(), err error) {
	return lockFile(ctx, filepath.Join(d.Path, "lock"))
}

// LockZone keeps other changes of one zone out, but none of other zones.
func (d Dir) LockZone(ctx context.Context, zone string) (unlock func(), err error) {
	return lockFile(ctx, filepath.Join(d.Path, "zone-locks", zone))
}

// lockFile never removes the file: someone else may be waiting for it.
func lockFile(ctx context.Context, path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil // closing it also unlocks it
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			f.Close()
			return nil, fmt.Errorf("cannot lock %s: %w", f.Name(), err)
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, refusal.New(refusal.Busy, "Another change is still running. Try again later.")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// WriteJSON replaces a JSON file in the state directory as a whole.
func WriteJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return safefile.Replace(path, string(data)+"\n", safefile.Private)
}

// Replace backs up the old file first. tmp has its access already, see safefile.File.Access.
func (d Dir) Replace(name string, old safefile.File, tmp string) error {
	if _, err := d.Backup(name, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, old.Path); err != nil {
		return err
	}
	return safefile.SyncDir(filepath.Dir(old.Path))
}

// Backup saves a file before a change, and refuses if it changed since it was
// read.
func (d Dir) Backup(name string, old safefile.File) (stamp string, err error) {
	if err := os.MkdirAll(filepath.Join(d.Path, "backups"), 0o700); err != nil {
		return "", err
	}
	stamp = time.Now().UTC().Format(StampLayout)
	path := d.BackupPath(name, stamp)
	if err := safefile.Create(path, old.Text, 0o600); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(path) // if it stays, the history only lists one change too many
		}
	}()
	now, err := os.ReadFile(old.Path)
	if err != nil {
		return "", err
	}
	if string(now) != old.Text {
		return "", refusal.New(refusal.Busy, "Someone else has just changed %s. Try again.", old.Path)
	}
	return stamp, d.prune(name, stamp)
}

// BackupName is what the backups of a file of the configuration are named after. No zone
// can have a name with "@". It is the whole path, so that files of the same name in other
// directories stay apart, cut to fit into a file name.
func BackupName(path string) string {
	name := strings.ReplaceAll(path, "/", "@")
	return "@" + strings.TrimPrefix(name[max(len(name)-200, 0):], "@")
}

// BackupPath is the file of the backup of name made at stamp.
func (d Dir) BackupPath(name, stamp string) string {
	return filepath.Join(d.Path, "backups", name+"-"+stamp)
}

// deletionPath is an empty file that tells the history that a backup was made to
// delete the zone.
func (d Dir) deletionPath(name, stamp string) string {
	return filepath.Join(d.Path, "deletions", name+"-"+stamp)
}

// MarkDeletion notes that the backup of name at stamp was made to delete the zone.
func (d Dir) MarkDeletion(name, stamp string) error {
	if err := os.MkdirAll(filepath.Join(d.Path, "deletions"), 0o700); err != nil {
		return err
	}
	return os.WriteFile(d.deletionPath(name, stamp), nil, 0o600)
}

// IsDeletion reports whether the backup of name at stamp was made to delete the zone.
func (d Dir) IsDeletion(name, stamp string) bool {
	_, err := os.Lstat(d.deletionPath(name, stamp))
	return err == nil
}

// Stamps returns each file's backup times, oldest first.
func (d Dir) Stamps() (map[string][]string, error) { return d.StampsIn("backups") }

// StampsIn is Stamps for one of the directories that name their files like backups.
func (d Dir) StampsIn(dir string) (map[string][]string, error) {
	entries, err := os.ReadDir(filepath.Join(d.Path, dir)) // sorted by name, so by time
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("look for %s: %w", dir, err)
	}
	stamps := map[string][]string{}
	for _, e := range entries {
		// A name of a zone can have a "-", but a stamp cannot.
		i := strings.LastIndexByte(e.Name(), '-')
		if i < 0 {
			continue
		}
		name, stamp := e.Name()[:i], e.Name()[i+1:]
		if _, ok := ParseStamp(stamp); ok {
			stamps[name] = append(stamps[name], stamp)
		}
	}
	return stamps, nil
}

// ParseStamp accepts only stamps exactly as Backup writes them.
func ParseStamp(stamp string) (time.Time, bool) {
	t, err := time.Parse(StampLayout, stamp)
	return t, err == nil && t.Format(StampLayout) == stamp
}

// prune never removes the backup just made, even if a set-back clock makes it
// look old.
func (d Dir) prune(name, made string) error {
	if d.Keep <= 0 {
		return nil
	}
	all, err := d.Stamps()
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(all[name], func(stamp string) bool { return stamp == made })
	for _, stamp := range others[:max(len(others)-d.Keep+1, 0)] {
		if err := os.Remove(d.BackupPath(name, stamp)); err != nil {
			return fmt.Errorf("remove an old backup of %s: %w", name, err)
		}
		err := os.Remove(d.deletionPath(name, stamp))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove an old backup of %s: %w", name, err)
		}
	}
	return nil
}
