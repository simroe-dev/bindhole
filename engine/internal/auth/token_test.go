package auth

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadTokenCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	token, err := LoadToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) < 26 { // 26 base32 characters are 130 bits
		t.Errorf("token %q is too short", token)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the file has mode %o, want 600", info.Mode().Perm())
	}
	again, err := LoadToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if again != token {
		t.Errorf("the second start reads %q instead of %q", again, token)
	}
}

func TestLoadTokenFile(t *testing.T) {
	const token = "0123456789abcdef"
	for _, tc := range []struct {
		name, content string
		mode          os.FileMode
		ok            bool
	}{
		{"plain", token, 0o600, true},
		{"with newline", token + "\r\n", 0o600, true},
		{"read-only", token, 0o400, true},
		{"readable by the group", token, 0o640, false},
		{"readable by everyone", token, 0o604, false},
		{"writable by the group", token, 0o620, false},
		{"empty", "", 0o600, false},
		{"blank", " \n", 0o600, false},
		{"short", token[:15], 0o600, false},
	} {
		path := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, tc.mode); err != nil { // WriteFile applies the umask
			t.Fatal(err)
		}
		got, err := LoadToken(path)
		if tc.ok && (err != nil || got != token) {
			t.Errorf("%s: got %q, %v", tc.name, got, err)
		}
		if !tc.ok && (err == nil || got != "") {
			t.Errorf("%s: got %q without an error", tc.name, got)
		}
	}
}

// Who owns the file could have written a token of their own into it.
func TestLoadTokenOfAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give a file away")
	}
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	if token, err := LoadToken(path); err == nil || token != "" {
		t.Errorf("got %q, %v", token, err)
	}
}

func TestLoadTokenMissingDirectory(t *testing.T) {
	if token, err := LoadToken(filepath.Join(t.TempDir(), "missing", "token")); err == nil || token != "" {
		t.Errorf("got %q, %v", token, err)
	}
}
