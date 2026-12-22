package bind

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// StateDir is the directory with the lock file and the backups. Everything that
// changes a file of BIND goes through it.
type StateDir struct {
	Dir  string
	Keep int // the newest backups of each file that stay; 0: all
}

const lockTimeout = 20 * time.Second

// stampLayout is how the name of a backup says when it was made, in UTC.
const stampLayout = "20060102T150405.000000Z"

// lock makes sure that nobody else changes a file, not even another process.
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

// file is a file as it was when bindhole read it.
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

// writeTemp puts a text into a temporary file, which the caller has to rename or
// remove.
func writeTemp(dir, text string) (path string, err error) {
	tmp, err := os.CreateTemp(dir, ".bindhole-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.WriteString(text)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// SyncDir makes sure that a new name in a directory is still there after a power
// cut.
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// create gives a temporary file its final name. Unlike a rename, this fails if
// someone has just made a file with that name.
func create(tmp, path string) error {
	if err := os.Chmod(tmp, 0o644); err != nil { // named is another user
		return err
	}
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	if err := SyncDir(filepath.Dir(path)); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// replace renames a temporary file over an old one, after a backup of that.
func (d StateDir) replace(name string, old file, tmp string) error {
	// named is another user. It must not lose its access to the file, and nobody
	// must gain any.
	if owner, ok := old.info.Sys().(*syscall.Stat_t); ok {
		if err := os.Chown(tmp, int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, old.info.Mode().Perm()); err != nil {
		return err
	}
	if err := copyAttributes(old.path, tmp); err != nil {
		return err
	}
	if err := d.backup(name, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, old.path); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(old.path))
}

// copyAttributes copies what the owner and the mode of a file do not say: its
// access control list, and the label that SELinux has for it.
func copyAttributes(from, to string) error {
	const acl, label = "system.posix_acl_access", "security.selinux"
	value := make([]byte, 64<<10) // the most that Linux allows
	n, err := syscall.Getxattr(from, acl, value)
	if err == nil {
		err = syscall.Setxattr(to, acl, value[:n], 0)
	} else if err == syscall.ENODATA { // but the new file can have one from its directory
		err = syscall.Removexattr(to, acl)
	}
	if err != nil && err != syscall.ENODATA && err != syscall.ENOTSUP {
		return fmt.Errorf("cannot copy the access control list of %s: %w", from, err)
	}
	// Where bindhole may not set the label, the file has the one of its directory.
	if n, err := syscall.Getxattr(from, label, value); err == nil {
		syscall.Setxattr(to, label, value[:n], 0)
	}
	return nil
}

// backup saves the content of a file that is about to change. It also notices if
// someone else has changed the file in the meantime.
func (d StateDir) backup(name string, old file) error {
	if err := os.MkdirAll(filepath.Join(d.Dir, "backups"), 0o700); err != nil {
		return err
	}
	stamp := time.Now().UTC().Format(stampLayout)
	f, err := os.OpenFile(d.backupPath(name, stamp), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(old.text)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	now, err := os.ReadFile(old.path)
	if err != nil {
		return err
	}
	if string(now) != old.text {
		return refuse(Busy, "Someone else has just changed %s. Try again.", old.path)
	}
	return d.prune(name, stamp)
}

// backupPath returns the path of the backup of a file from that time.
func (d StateDir) backupPath(name, stamp string) string {
	return filepath.Join(d.Dir, "backups", name+"-"+stamp)
}

// stamps returns when the backups of each file were made, the oldest first.
func (d StateDir) stamps() (map[string][]string, error) {
	entries, err := os.ReadDir(filepath.Join(d.Dir, "backups")) // sorted by name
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

// parseStamp returns when a backup was made, and whether the text is a stamp.
func parseStamp(stamp string) (time.Time, bool) {
	t, err := time.Parse(stampLayout, stamp)
	return t, err == nil && t.Format(stampLayout) == stamp
}

// prune removes the oldest backups of a file, so that at most Keep stay. The one
// that was just made stays even if the clock has been set back, and it looks old.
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
	}
	return nil
}
