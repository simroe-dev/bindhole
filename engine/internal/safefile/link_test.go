package safefile

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

const (
	aclAccess  = "system.posix_acl_access"
	aclDefault = "system.posix_acl_default" // what new files in a directory get
)

// Nothing is lost if two processes create the same file.
func TestCreateDoesNotReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x")
	for i, want := range []error{nil, fs.ErrExist} {
		tmp, err := Temp(dir, []string{"first", "second"}[i], Readable)
		if err != nil {
			t.Fatal(err)
		}
		if err := Link(tmp, path); !errors.Is(err, want) {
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
