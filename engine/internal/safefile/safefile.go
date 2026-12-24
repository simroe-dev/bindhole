// Package safefile writes files so that neither a crash nor another user of the directory can
// leave half a file, or one that the wrong user may read.
package safefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Access sets who may use a new file. It works on the open file, never on its name: where
// others can change the directory, they could make the name a link to any file.
type Access func(*os.File) error

// Private leaves the file to the user who makes it.
func Private(*os.File) error { return nil }

// Temp writes text to a new file in dir. The caller renames or removes it.
func Temp(dir, text string, set Access) (path string, err error) {
	tmp, err := os.CreateTemp(dir, ".bindhole-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.WriteString(text)
	if err == nil {
		err = set(tmp)
	}
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name()) // a leftover temporary file does no harm
		return "", err
	}
	return tmp.Name(), nil
}

// Replace swaps the content of path in one step, or makes the file.
func Replace(path, text string, set Access) error {
	dir := filepath.Dir(path)
	tmp, err := Temp(dir, text, set)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp) // a leftover temporary file does no harm
		return err
	}
	return SyncDir(dir)
}

// Create makes the file, and never touches one that is already there.
func Create(path, text string, perm fs.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	// Without Sync, a power cut could leave an empty file.
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = SyncDir(filepath.Dir(path))
	}
	if err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// SyncDir makes a new name in a directory survive a power cut.
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// OwnedByRoot reports whether a file belongs to root, or to the user that runs bindholed.
func OwnedByRoot(info fs.FileInfo) bool {
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && (owner.Uid == 0 || int(owner.Uid) == os.Geteuid())
}

// OnlyRootChanges reports whether nobody else than root can write to a file.
func OnlyRootChanges(info fs.FileInfo) bool {
	return OwnedByRoot(info) && info.Mode().Perm()&0o022 == 0
}
