package bind

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

const (
	aclAccess  = "system.posix_acl_access"
	aclDefault = "system.posix_acl_default" // what new files in a directory get
)

// readableBy returns an access control list as Linux has it: the owner can read
// and write, and one more user can read.
func readableBy(uid byte) string {
	return "\x02\x00\x00\x00" + // the version
		"\x01\x00\x06\x00\xff\xff\xff\xff" + // the owner
		"\x02\x00\x04\x00" + string([]byte{uid}) + "\x00\x00\x00" + // the other user
		"\x04\x00\x00\x00\xff\xff\xff\xff" + // the group
		"\x10\x00\x04\x00\xff\xff\xff\xff" + // the most that the two above get
		"\x20\x00\x00\x00\xff\xff\xff\xff" // everyone else
}

func attribute(t *testing.T, path, name string) string {
	t.Helper()
	value := make([]byte, 1024)
	n, err := syscall.Getxattr(path, name, value)
	if err != nil && err != syscall.ENODATA {
		t.Fatal(err)
	}
	return string(value[:max(n, 0)])
}

// Other users could keep bindhole from working if they could open the lock file.
func TestLockIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	unlock, err := StateDir{Dir: dir}.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if got := mode(t, filepath.Join(dir, "lock")); got != 0o600 {
		t.Errorf("the mode is %v", got)
	}
}

func TestLockFails(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "file"), "")
	if err := os.MkdirAll(filepath.Join(dir, "state", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]error{"file": syscall.ENOTDIR, "state": syscall.EISDIR} {
		state := StateDir{Dir: filepath.Join(dir, name)}
		if _, err := state.lock(t.Context()); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", name, err, want)
		}
	}
}

// named is another user, and must be able to read the new file just like the old
// one. But nobody else must.
func TestReplaceKeepsAccess(t *testing.T) {
	const uid, gid = 1, 2
	for _, tc := range []struct {
		name          string
		fileACL, dirs string
	}{
		{"without access control lists", "", ""},
		{"the file has a list", readableBy(53), ""},
		{"the directory gives a list to new files", "", readableBy(54)},
		{"both", readableBy(53), readableBy(54)},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "x")
		writeFile(t, path, "old")
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, uid, gid); errors.Is(err, fs.ErrPermission) {
			t.Skip("only root can do this")
		} else if err != nil {
			t.Fatal(err)
		}
		for attr, value := range map[string]string{aclAccess: tc.fileACL, aclDefault: tc.dirs} {
			target := path
			if attr == aclDefault {
				target = dir
			}
			if value == "" {
				continue
			}
			if err := syscall.Setxattr(target, attr, []byte(value), 0); err == syscall.ENOTSUP {
				t.Skip("there are no access control lists here")
			} else if err != nil {
				t.Fatal(err)
			}
		}

		old, err := readFile(path)
		if err != nil {
			t.Fatal(err)
		}
		tmp, err := writeTemp(dir, "new")
		if err != nil {
			t.Fatal(err)
		}
		state := StateDir{Dir: t.TempDir()}
		if err := state.replace("x", old, tmp); err != nil {
			t.Fatal(err)
		}

		if got := read(t, path); got != "new" {
			t.Errorf("%s: the file is %q", tc.name, got)
		}
		wantBackups(t, state, map[string]string{"x": "old"})
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if owner := info.Sys().(*syscall.Stat_t); owner.Uid != uid || owner.Gid != gid || info.Mode() != 0o640 {
			t.Errorf("%s: the file has the mode %v and belongs to %d:%d", tc.name, info.Mode(), owner.Uid, owner.Gid)
		}
		if got := attribute(t, path, aclAccess); got != tc.fileACL {
			t.Errorf("%s: the list is %x, want %x", tc.name, got, tc.fileACL)
		}
	}
}

// Nothing is lost if two processes create the same file.
func TestCreateDoesNotReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x")
	for i, want := range []error{nil, fs.ErrExist} {
		tmp, err := writeTemp(dir, []string{"first", "second"}[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := create(tmp, path); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	if got := read(t, path); got != "first" {
		t.Errorf("the file is %q", got)
	}
	if got := mode(t, path); got != 0o644 {
		t.Errorf("the mode is %v", got)
	}
}

func TestSyncDir(t *testing.T) {
	if err := SyncDir(t.TempDir()); err != nil {
		t.Error(err)
	}
	if err := SyncDir(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}
