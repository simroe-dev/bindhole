package tlscert

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var testNames = []string{"ns1", "localhost", "192.0.2.1", "2001:db8::1"}

func tempFiles(t *testing.T) Files {
	t.Helper()
	return In(t.TempDir())
}

func create(t *testing.T, f Files) {
	t.Helper()
	if created, err := f.Create(testNames); err != nil || !created {
		t.Fatalf("Create: %v, %v", created, err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// renew copies a file of one pair over that of another, as a renewal does. The
// time makes the change visible, as tests are faster than file times.
func renew(t *testing.T, from, to string, when time.Time) {
	t.Helper()
	if err := os.WriteFile(to, readFile(t, from), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(to, when, when); err != nil {
		t.Fatal(err)
	}
}

func loadPair(t *testing.T, f Files) *tls.Certificate {
	t.Helper()
	pair, err := tls.LoadX509KeyPair(f.Cert, f.Key)
	if err != nil {
		t.Fatal(err)
	}
	return &pair
}

func serves(t *testing.T, loader *Loader, want Files) {
	t.Helper()
	got, err := loader.Certificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Certificate[0], loadPair(t, want).Certificate[0]) {
		t.Error("the loader serves another certificate")
	}
}

func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s exists: %v", path, err)
	}
}

func TestCreate(t *testing.T) {
	files := tempFiles(t)
	create(t, files)
	for path, perm := range map[string]fs.FileMode{files.Key: 0o600, files.Cert: 0o644} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != perm {
			t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), perm)
		}
	}
	leaf := loadPair(t, files).Leaf
	want := []string{"localhost", "ns1"}
	if got := slices.Sorted(slices.Values(leaf.DNSNames)); !slices.Equal(got, want) {
		t.Errorf("DNSNames are %v", got)
	}
	var ips []string
	for _, ip := range leaf.IPAddresses {
		ips = append(ips, ip.String())
	}
	if !slices.Equal(ips, []string{"192.0.2.1", "2001:db8::1"}) {
		t.Errorf("IPAddresses are %v", ips)
	}
	if valid := leaf.NotAfter.Sub(leaf.NotBefore); valid > 825*24*time.Hour {
		t.Errorf("valid for %v, want at most 825 days", valid)
	}
}

func TestCreateKeepsAPair(t *testing.T) {
	files := tempFiles(t)
	create(t, files)
	cert, key := readFile(t, files.Cert), readFile(t, files.Key)
	if created, err := files.Create(testNames); err != nil || created {
		t.Fatalf("the second Create: %v, %v", created, err)
	}
	if !bytes.Equal(readFile(t, files.Cert), cert) || !bytes.Equal(readFile(t, files.Key), key) {
		t.Error("the files changed")
	}
}

func TestCreateWithHalfAPair(t *testing.T) {
	for _, keep := range []string{"the certificate", "the key"} {
		t.Run(keep, func(t *testing.T) {
			files := tempFiles(t)
			create(t, files)
			present, gone := files.Cert, files.Key
			if keep == "the key" {
				present, gone = gone, present
			}
			if err := os.Remove(gone); err != nil {
				t.Fatal(err)
			}
			before := readFile(t, present)
			created, err := files.Create(testNames)
			if created || err == nil || !strings.Contains(err.Error(), gone+" is missing") {
				t.Errorf("Create: %v, %v", created, err)
			}
			if !bytes.Equal(readFile(t, present), before) {
				t.Errorf("%s changed", present)
			}
			absent(t, gone)
		})
	}
}

func TestCreateDoesNotWriteThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	files := In(dir)
	target := filepath.Join(dir, "elsewhere.pem")
	if err := os.Symlink(target, files.Cert); err != nil {
		t.Fatal(err)
	}
	if created, err := files.Create(testNames); created || err == nil {
		t.Errorf("Create: %v, %v", created, err)
	}
	absent(t, target)
	absent(t, files.Key)
}

func TestLoadWithoutFiles(t *testing.T) {
	if _, err := Load(tempFiles(t)); err == nil {
		t.Error("no error")
	}
}

func TestLoaderFollowsRenewals(t *testing.T) {
	files, first, second := tempFiles(t), tempFiles(t), tempFiles(t)
	create(t, files)
	create(t, first)
	create(t, second)
	loader, err := Load(files)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	renew(t, first.Cert, files.Cert, later)
	renew(t, first.Key, files.Key, later)
	serves(t, loader, first)

	// Half a renewal: the last good pair stays until the key follows.
	later = later.Add(time.Hour)
	renew(t, second.Cert, files.Cert, later)
	serves(t, loader, first)
	renew(t, second.Key, files.Key, later)
	serves(t, loader, second)

	// A file that is gone for a moment changes nothing.
	if err := os.Remove(files.Key); err != nil {
		t.Fatal(err)
	}
	serves(t, loader, second)
}

func TestLoaderTriesAgain(t *testing.T) {
	files, next := tempFiles(t), tempFiles(t)
	create(t, files)
	create(t, next)
	loader, err := Load(files)
	if err != nil {
		t.Fatal(err)
	}
	old := tempFiles(t)
	renew(t, files.Cert, old.Cert, time.Now())
	renew(t, files.Key, old.Key, time.Now())
	later := time.Now().Add(time.Hour)
	renew(t, next.Cert, files.Cert, later)
	renew(t, next.Key, files.Key, later)
	// As after a failed attempt to read these very files.
	if loader.seen, err = files.stat(); err != nil {
		t.Fatal(err)
	}
	loader.failed = time.Now()
	serves(t, loader, old)
	loader.failed = time.Now().Add(-retryAfter)
	serves(t, loader, next)
	if !loader.failed.IsZero() {
		t.Error("the failure is not forgotten")
	}
}

func TestPin(t *testing.T) {
	files := tempFiles(t)
	create(t, files)
	pin, err := files.Pin()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(loadPair(t, files).Leaf.RawSubjectPublicKeyInfo)
	if want := "sha256//" + base64.StdEncoding.EncodeToString(sum[:]); pin != want {
		t.Errorf("Pin is %q, want %q", pin, want)
	}
}
