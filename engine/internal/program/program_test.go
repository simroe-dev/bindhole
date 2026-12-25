package program

import (
	"os"
	"testing"
)

// The programs of BIND read what others give them, so they never run as root.
func TestNoAccountOfRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root switches accounts")
	}
	if account, err := FindAccount("root"); err == nil {
		t.Errorf("got %+v", account)
	}
}
