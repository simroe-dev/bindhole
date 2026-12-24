package bind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"bindhole/engine/internal/safefile"
)

// StateDir holds the locks and the backups; every change to a file of BIND goes
// through it.
type StateDir struct {
	Dir  string
	Keep int // the newest backups of each file that stay; 0: all
}

const lockTimeout = 20 * time.Second

// stampLayout dates backup names, in UTC; the history and uninstall.sh --purge
// rely on it.
const stampLayout = "20060102T150405.000000Z"

// lock keeps other changes of named.conf by bindhole out meanwhile, from other processes
// too. Whoever also needs lockZone has to take that one first.
func (d StateDir) lock(ctx context.Context) (unlock func(), err error) {
	return lockFile(ctx, filepath.Join(d.Dir, "lock"))
}

// lockZone keeps other changes of one zone out, but none of other zones.
func (d StateDir) lockZone(ctx context.Context, zone string) (unlock func(), err error) {
	return lockFile(ctx, filepath.Join(d.Dir, "zone-locks", zone))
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

// readable is for a new file that named, another user, has to read.
func readable(f *os.File) error { return f.Chmod(0o644) }

// forNamed is for a new file with zone data or a configuration: besides root, only the
// group of named may read it.
func forNamed(account *Account) safefile.Access {
	if account == nil {
		return readable
	}
	return func(f *os.File) error {
		return errors.Join(f.Chown(-1, int(account.Gid)), f.Chmod(0o640))
	}
}

// privateOr is for copies of the configuration, which can have keys: besides root, only named
// may read them.
func privateOr(account *Account) safefile.Access {
	if account == nil {
		return safefile.Private
	}
	return forNamed(account)
}

// accessOf is for a file that replaces old: named must not lose its access to
// it, and nobody must gain any.
func accessOf(old file) safefile.Access {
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

// writeState replaces a JSON file in the state directory as a whole.
func writeState(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return safefile.Replace(path, string(data)+"\n", safefile.Private)
}

// create links tmp to path: unlike a rename, that fails if the name was just
// taken.
func create(tmp, path string) error {
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	if err := safefile.SyncDir(filepath.Dir(path)); err != nil {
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
	return safefile.SyncDir(filepath.Dir(old.path))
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
		if err := unix.Fsetxattr(fd, label, value[:n], 0); err != nil && err != syscall.ENOTSUP {
			slog.Warn("the new file has the SELinux label of its directory", "file", from, "error", err)
		}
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
	if err := safefile.Create(path, old.text, 0o600); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(path) // if it stays, the history only lists one change too many
		}
	}()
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
func (d StateDir) stamps() (map[string][]string, error) { return d.stampsIn("backups") }

// stampsIn is stamps for one of the directories that name their files like backups.
func (d StateDir) stampsIn(dir string) (map[string][]string, error) {
	entries, err := os.ReadDir(filepath.Join(d.Dir, dir)) // sorted by name, so by time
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
