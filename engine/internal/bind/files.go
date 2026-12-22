package bind

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// StateDir is the directory with the lock file and the backups. Everything that
// changes a file of BIND goes through it.
type StateDir string

const lockTimeout = 20 * time.Second

// lock makes sure that nobody else changes a file, not even another process.
func (d StateDir) lock(ctx context.Context) (unlock func(), err error) {
	if err := os.MkdirAll(string(d), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(string(d), "lock"), os.O_RDWR|os.O_CREATE, 0o600)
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
	dir := filepath.Join(string(d), "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000Z")
	f, err := os.OpenFile(filepath.Join(dir, name+"-"+stamp), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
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
	return nil
}
