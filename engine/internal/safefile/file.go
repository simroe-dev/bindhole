package safefile

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// File is a file as it was read, to keep its owner and mode and to notice changes.
type File struct {
	Path string // without symlinks
	Info fs.FileInfo
	Text string
}

// ErrNotRegular says that a path does not lead to a regular file.
var ErrNotRegular = errors.New("is not a regular file")

// Read reads a regular file.
func Read(path string) (File, error) {
	// Renaming a file over a symlink would replace the link, not its target.
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return File{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s %w", path, ErrNotRegular)
	}
	data, err := os.ReadFile(path)
	return File{path, info, string(data)}, err
}

// Readable is for a new file that another user, such as named, has to read.
func Readable(f *os.File) error { return f.Chmod(0o644) }

// Group is for a new file that besides root only the group may read.
func Group(gid int) Access {
	return func(f *os.File) error {
		return errors.Join(f.Chown(-1, gid), f.Chmod(0o640))
	}
}

// Access is for a file that replaces old: no user must lose their access to it, and nobody
// must gain any.
func (old File) Access() Access {
	return func(f *os.File) error {
		if owner, ok := old.Info.Sys().(*syscall.Stat_t); ok {
			if err := f.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
				return err
			}
		}
		if err := f.Chmod(old.Info.Mode().Perm()); err != nil {
			return err
		}
		return copyAttributes(old.Path, f)
	}
}

// Link links tmp to path: unlike a rename, that fails if the name was just taken.
func Link(tmp, path string) error {
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	if err := SyncDir(filepath.Dir(path)); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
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
