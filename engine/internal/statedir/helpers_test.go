package statedir

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// wantBackups wants the content of each backup by its file's name, without the directories
// that the names of backups of the configuration have.
func wantBackups(t *testing.T, dir Dir, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for _, name := range files(t, filepath.Join(dir.Path, "backups")) {
		of := backupStamp.ReplaceAllString(name, "")
		of = of[strings.LastIndexByte(of, '@')+1:]
		got[of] += read(t, filepath.Join(dir.Path, "backups", name))
	}
	if !maps.Equal(got, want) {
		t.Errorf("the backups are\n%q\nwant\n%q", got, want)
	}
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

var backupStamp = regexp.MustCompile(`-20\d{6}T\d{6}\.\d{6}Z$`)
