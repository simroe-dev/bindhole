package bind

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

	"golang.org/x/sys/unix"
)

// StateDir holds the lock and the backups; every change to a file of BIND goes
// through it.
type StateDir struct {
	Dir  string
	Keep int // the newest backups of each file that stay; 0: all
}

const lockTimeout = 20 * time.Second

// stampLayout dates backup names, in UTC; the history and uninstall.sh --purge
// rely on it.
const stampLayout = "20060102T150405.000000Z"

// lock keeps other changes by bindhole out meanwhile, from other processes too.
func (d StateDir) lock(ctx context.Context) (unlock func(), err error) {
	if err := os.MkdirAll(d.Dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(d.Dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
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
			return nil, refuse(Busy, "Another change is still running. Try again later.")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// file keeps what bindhole read, to keep owner and mode and to notice changes.
type file struct {
	path string // without symlinks
	info fs.FileInfo
	text string
}

var errNotRegular = errors.New("is not a regular file")

func readFile(path string) (file, error) {
	// Renaming a file over a symlink would replace the link, not its target.
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return file{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return file{}, err
	}
	if !info.Mode().IsRegular() {
		return file{}, fmt.Errorf("%s %w", path, errNotRegular)
	}
	data, err := os.ReadFile(path)
	return file{path, info, string(data)}, err
}

// access sets who may use a new file. It works on the open file, never on its
// name: named can change some of the directories that bindholed writes in, and
// could make the name a link to any file.
type access func(*os.File) error

// private leaves the file to root alone, as os.CreateTemp made it.
func private(*os.File) error { return nil }

// readable is for a new file that named, another user, has to read.
func readable(f *os.File) error { return f.Chmod(0o644) }

// accessOf is for a file that replaces old: named must not lose its access to
// it, and nobody must gain any.
func accessOf(old file) access {
	return func(f *os.File) error {
		if owner, ok := old.info.Sys().(*syscall.Stat_t); ok {
			if err := f.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
				return err
			}
		}
		if err := f.Chmod(old.info.Mode().Perm()); err != nil {
			return err
		}
		return copyAttributes(old.path, f)
	}
}

// writeTemp leaves renaming or removing the file to the caller.
func writeTemp(dir, text string, set access) (path string, err error) {
	tmp, err := os.CreateTemp(dir, ".bindhole-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.WriteString(text)
	if err == nil {
		err = set(tmp)
	}
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// writeState replaces a JSON file in the state directory as a whole.
func writeState(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := writeTemp(dir, string(data)+"\n", private)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp) // a leftover temporary file does no harm
		return err
	}
	return SyncDir(dir)
}

// SyncDir makes a new name in a directory survive a power cut.
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// create links tmp to path: unlike a rename, that fails if the name was just
// taken.
func create(tmp, path string) error {
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	if err := SyncDir(filepath.Dir(path)); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// replace backs up the old file first. tmp has its access already, see accessOf.
func (d StateDir) replace(name string, old file, tmp string) error {
	if _, err := d.backup(name, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, old.path); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(old.path))
}

// copyAttributes keeps the access that owner and mode do not cover: ACL and
// SELinux label.
func copyAttributes(from string, to *os.File) error {
	const acl, label = "system.posix_acl_access", "security.selinux"
	value := make([]byte, 64<<10) // the most that Linux allows
	fd := int(to.Fd())
	n, err := syscall.Getxattr(from, acl, value)
	if err == nil {
		err = unix.Fsetxattr(fd, acl, value[:n], 0)
	} else if err == syscall.ENODATA { // but the new file can have one from its directory
		err = unix.Fremovexattr(fd, acl)
	}
	if err != nil && err != syscall.ENODATA && err != syscall.ENOTSUP {
		return fmt.Errorf("cannot copy the access control list of %s: %w", from, err)
	}
	// Where bindhole may not set the label, the file has the one of its directory.
	if n, err := syscall.Getxattr(from, label, value); err == nil {
		unix.Fsetxattr(fd, label, value[:n], 0)
	}
	return nil
}

// backup saves a file before a change, and refuses if it changed since it was
// read.
func (d StateDir) backup(name string, old file) (stamp string, err error) {
	if err := os.MkdirAll(filepath.Join(d.Dir, "backups"), 0o700); err != nil {
		return "", err
	}
	stamp = time.Now().UTC().Format(stampLayout)
	path := d.backupPath(name, stamp)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(path) // if it stays, the history only lists one change too many
		}
	}()
	_, err = f.WriteString(old.text)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", err
	}
	if err := SyncDir(filepath.Dir(path)); err != nil {
		return "", err
	}
	now, err := os.ReadFile(old.path)
	if err != nil {
		return "", err
	}
	if string(now) != old.text {
		return "", refuse(Busy, "Someone else has just changed %s. Try again.", old.path)
	}
	return stamp, d.prune(name, stamp)
}

func (d StateDir) backupPath(name, stamp string) string {
	return filepath.Join(d.Dir, "backups", name+"-"+stamp)
}

// deletionPath is an empty file that tells the history that a backup was made to
// delete the zone.
func (d StateDir) deletionPath(name, stamp string) string {
	return filepath.Join(d.Dir, "deletions", name+"-"+stamp)
}

func (d StateDir) markDeletion(name, stamp string) error {
	if err := os.MkdirAll(filepath.Join(d.Dir, "deletions"), 0o700); err != nil {
		return err
	}
	return os.WriteFile(d.deletionPath(name, stamp), nil, 0o600)
}

func (d StateDir) isDeletion(name, stamp string) bool {
	_, err := os.Lstat(d.deletionPath(name, stamp))
	return err == nil
}

// stamps returns each file's backup times, oldest first.
func (d StateDir) stamps() (map[string][]string, error) {
	entries, err := os.ReadDir(filepath.Join(d.Dir, "backups")) // sorted by name, so by time
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("look for backups: %w", err)
	}
	stamps := map[string][]string{}
	for _, e := range entries {
		// A name of a zone can have a "-", but a stamp cannot.
		i := strings.LastIndexByte(e.Name(), '-')
		if i < 0 {
			continue
		}
		name, stamp := e.Name()[:i], e.Name()[i+1:]
		if _, ok := parseStamp(stamp); ok {
			stamps[name] = append(stamps[name], stamp)
		}
	}
	return stamps, nil
}

// parseStamp accepts only stamps exactly as backup writes them.
func parseStamp(stamp string) (time.Time, bool) {
	t, err := time.Parse(stampLayout, stamp)
	return t, err == nil && t.Format(stampLayout) == stamp
}

// prune never removes the backup just made, even if a set-back clock makes it
// look old.
func (d StateDir) prune(name, made string) error {
	if d.Keep <= 0 {
		return nil
	}
	all, err := d.stamps()
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(all[name], func(stamp string) bool { return stamp == made })
	for _, stamp := range others[:max(len(others)-d.Keep+1, 0)] {
		if err := os.Remove(d.backupPath(name, stamp)); err != nil {
			return fmt.Errorf("remove an old backup of %s: %w", name, err)
		}
		err := os.Remove(d.deletionPath(name, stamp))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove an old backup of %s: %w", name, err)
		}
	}
	return nil
}
