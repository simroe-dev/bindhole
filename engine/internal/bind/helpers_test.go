package bind

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/statedir"
)

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func parseValues(t *testing.T, text string) map[string]json.RawMessage {
	t.Helper()
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &values); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
	return values
}

// fakeJournal returns a Journal that runs testdata/fake-journalctl.sh, and a
// function that returns the arguments of the last call.
func fakeJournal(t *testing.T, env map[string]string) (querylog.Journal, func() []string) {
	t.Helper()
	path, err := filepath.Abs("../bind/testdata/fake-journalctl.sh")
	if err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKE_JOURNAL_ARGS", args)
	for key, value := range env {
		t.Setenv("FAKE_JOURNAL_"+key, value)
	}
	return querylog.Journal{Path: path, Unit: "named"}, func() []string {
		data, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
}

// wantBackups wants the content of each backup by its file's name, without the directories
// that the names of backups of the configuration have.
func wantBackups(t *testing.T, dir statedir.Dir, want map[string]string) {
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

var backupStamp = regexp.MustCompile(`-20\d{6}T\d{6}\.\d{6}Z$`)

// configRefused matches a refusal of named.conf that says message.
func configRefused(message string) func(error) bool {
	return func(err error) bool {
		refused, ok := errors.AsType[*refusal.Error](err)
		// Exemption: compares message text, as it is what the web UI shows.
		return ok && refused.Key == refusal.ConfigUnsupported && strings.Contains(refused.Message, message)
	}
}

func noSuchFile(prefix string) func(error) bool {
	return func(err error) bool {
		failed, ok := errors.AsType[*fs.PathError](err)
		return ok && errors.Is(err, fs.ErrNotExist) && strings.HasPrefix(failed.Path, prefix)
	}
}

// testConf returns a named.conf that only includes bindhole's empty file, in a
// directory with nothing else.
func testConf(t *testing.T) *namedconf.Conf {
	t.Helper()
	dir := t.TempDir()
	c := &namedconf.Conf{
		Path:      filepath.Join(dir, "named.conf"),
		ZoneConf:  filepath.Join(dir, "named.conf.bindhole"),
		StateDir:  statedir.Dir{Path: filepath.Join(dir, "state")},
		Checkconf: fakeCheckconf(t),
	}
	writeFile(t, c.Path, "include \""+c.ZoneConf+"\";\n")
	writeFile(t, c.ZoneConf, "")
	return c
}

// fakeCheckconf runs testdata/fake-checkconf.sh, which rejects "reject me",
// missing files and duplicate zones.
func fakeCheckconf(t *testing.T) program.Checkconf {
	t.Helper()
	path, err := filepath.Abs("../bind/testdata/fake-checkconf.sh")
	if err != nil {
		t.Fatal(err)
	}
	return program.Checkconf{Path: path}
}

// fakeCheckzone runs testdata/fake-checkzone.sh, which finds every zone good
// unless the text "reject me" or "warn me" is in it.
func fakeCheckzone(t *testing.T) program.Checkzone {
	t.Helper()
	path, err := filepath.Abs("../bind/testdata/fake-checkzone.sh")
	if err != nil {
		t.Fatal(err)
	}
	return program.Checkzone{Path: path}
}

// script returns a Checkzone that runs some shell code. $6 is the zone file.
func script(t *testing.T, code string) program.Checkzone {
	t.Helper()
	path := filepath.Join(t.TempDir(), "named-checkzone")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+code+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return program.Checkzone{Path: path}
}
