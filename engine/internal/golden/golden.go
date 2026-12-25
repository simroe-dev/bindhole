// Package golden keeps files that tests make, such as those that tell the web UI about the
// engine. A test fails if what it makes is not in the file any more.
package golden

import (
	"flag"
	"os"
	"testing"
)

var write = flag.Bool("write-files", false, "write the files of the tests anew, see make web-answers")

// Check compares got with the file at path, or writes it with -write-files.
func Check(t testing.TB, path, got string) {
	t.Helper()
	if *write {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is out of date: run make web-answers, then make test-web (%v)", path, err)
	}
}
