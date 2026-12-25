package bind

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeCheckzone runs testdata/fake-checkzone.sh, which finds every zone good
// unless the text "reject me" or "warn me" is in it.
func fakeCheckzone(t *testing.T) Checkzone {
	t.Helper()
	path, err := filepath.Abs("testdata/fake-checkzone.sh")
	if err != nil {
		t.Fatal(err)
	}
	return Checkzone{Path: path}
}

// script returns a Checkzone that runs some shell code. $6 is the zone file.
func script(t *testing.T, code string) Checkzone {
	t.Helper()
	path := filepath.Join(t.TempDir(), "named-checkzone")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+code+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return Checkzone{Path: path}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckzone(t *testing.T) {
	// No shell is involved, so a strange path is still just one argument.
	file := filepath.Join(t.TempDir(), "my zone; touch $(id) 'x")
	for _, tc := range []struct {
		text     string
		notes    []string
		rejected string
	}{
		{"good", nil, ""},
		{"warn me", []string{"example.test/MX 'mail.example.test' has no address records (A or AAAA)"}, ""},
		{"a\nreject me", []string{"line 2: near 'reject me': syntax error"},
			"named would not load this zone: line 2: near 'reject me': syntax error."},
	} {
		writeFile(t, file, tc.text)
		notes, err := fakeCheckzone(t).Check(t.Context(), "example.test", file)
		wantLines(t, tc.text, notes, tc.notes)
		if tc.rejected != "" {
			wantError(t, tc.text, err, ZoneRejected, tc.rejected)
		} else if err != nil {
			t.Errorf("%s: %v", tc.text, err)
		}
	}
}

// The outputs are from the BIND in Debian 12 and 13, which agree on them.
func TestCheckNotes(t *testing.T) {
	const file = "/etc/bind/zones/.bindhole-1"
	for _, tc := range []struct {
		output string
		want   []string
	}{
		{"zone example.test/IN: loaded serial 1\nOK\n", nil},
		{"zone example.test/IN: example.test/MX 'mail.example.test' has no address records (A or AAAA)\n" +
			"zone example.test/IN: loaded serial 1\nOK\n",
			[]string{"example.test/MX 'mail.example.test' has no address records (A or AAAA)"}},
		{"dns_rdata_fromtext: " + file + ":7: near '1.2.3': bad dotted quad\n" +
			"zone example.test/IN: loading from master file " + file + " failed: bad dotted quad\n" +
			"zone example.test/IN: not loaded due to errors.\n",
			[]string{"line 7: near '1.2.3': bad dotted quad"}},
		{"dns_master_load: " + file + ":8: www.example.test: CNAME and other data\n" +
			"zone example.test/IN: loading from master file " + file + " failed: CNAME and other data\n" +
			"zone example.test/IN: not loaded due to errors.\n",
			[]string{"line 8: www.example.test: CNAME and other data"}},
		{"zone example.test/IN: has no NS records\nzone example.test/IN: not loaded due to errors.\n",
			[]string{"has no NS records"}},
		{"zone example.test/IN: loading from master file " + file + " failed: file not found\n" +
			"zone example.test/IN: not loaded due to errors.\n",
			[]string{"file not found"}},
		{file + ":9: TTL set to prior TTL (300)\nzone example.test/IN: loaded serial 1\nOK\n",
			[]string{"line 9: TTL set to prior TTL (300)"}},
		{"", nil},
	} {
		wantLines(t, tc.output, checkNotes(tc.output, "example.test", file), tc.want)
	}
}

func isMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist)
}

func exits(code int) func(error) bool {
	return func(err error) bool {
		exit, ok := errors.AsType[*exec.ExitError](err)
		return ok && exit.ExitCode() == code
	}
}

func killed(sig syscall.Signal) func(error) bool {
	return func(err error) bool {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			return false
		}
		status, ok := exit.Sys().(syscall.WaitStatus)
		return ok && status.Signal() == sig
	}
}

// A broken checker is the server's problem, not the zone's.
func TestCheckzoneBroken(t *testing.T) {
	crash := script(t, "echo 'zone example.test/IN: hm'; kill -SEGV $$")
	for name, tc := range map[string]struct {
		checkzone Checkzone
		is        func(error) bool
	}{
		"missing":      {Checkzone{Path: "/nonexistent/named-checkzone"}, isMissing},
		"wrong usage":  {script(t, "echo 'usage: x' >&2; exit 1"), exits(1)},
		"library gone": {script(t, "echo 'libdns.so: not found' >&2; exit 127"), exits(127)},
		"crash":        {crash, killed(syscall.SIGSEGV)},
	} {
		notes, err := tc.checkzone.Check(t.Context(), "example.test", "x")
		_, refused := errors.AsType[*Error](err)
		if refused || err == nil || !tc.is(err) || notes != nil {
			t.Errorf("%s: got %q, %v", name, notes, err)
		}
	}
}

func TestCheckzoneHangs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := script(t, "sleep 60").Check(ctx, "example.test", "x")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("it took %v to give up", took)
	}
}

func TestCheckconf(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "named.conf")
	names := strings.NewReplacer(dir+"/", "/etc/")
	for _, tc := range []struct {
		text     string
		lines    []string
		rejected string
	}{
		{"good", nil, ""},
		{"a\nwarn me\nwarn me", []string{"/etc/named.conf:2: option 'warn me' is deprecated", "/etc/named.conf:3: option 'warn me' is deprecated"}, ""},
		{"warn me\nreject me", []string{"/etc/named.conf:1: option 'warn me' is deprecated", "/etc/named.conf:2: unknown option 'reject me'"},
			"named would not accept this configuration: /etc/named.conf:1: option 'warn me' is deprecated; /etc/named.conf:2: unknown option 'reject me'."},
	} {
		writeFile(t, path, tc.text)
		lines, err := fakeCheckconf(t).Check(t.Context(), names, path)
		wantLines(t, tc.text, lines, tc.lines)
		if tc.rejected != "" {
			wantError(t, tc.text, err, ConfigRejected, tc.rejected)
		} else if err != nil {
			t.Errorf("%s: %v", tc.text, err)
		}
	}
}

// The outputs of named-checkconf -z are from BIND 9.18 and 9.20, which agree on
// them.
func TestCheckconfWithZones(t *testing.T) {
	run := func(output string, status int) ([]string, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "output")
		writeFile(t, path, output)
		return Checkconf{Path: script(t, fmt.Sprintf("cat '%s'; exit %d", path, status)).Path}.Check(t.Context(), sameNames, "-z", "x")
	}
	lines, err := run("zone a.test/IN: a.test/MX 'mail.a.test' has no address records (A or AAAA)\nzone a.test/IN: loaded serial 1\n"+
		"zone b.test/IN: loaded serial 2026121500 (DNSSEC signed)\n", 0)
	if err != nil {
		t.Error(err)
	}
	wantLines(t, "good zones", lines, []string{"zone a.test/IN: a.test/MX 'mail.a.test' has no address records (A or AAAA)"})
	_, err = run("zone a.test/IN: loaded serial 1\ndns_rdata_fromtext: /z/b.zone:4: near '1.2.3': bad dotted quad\n"+
		"zone b.test/IN: loading from master file /z/b.zone failed: bad dotted quad\nzone b.test/IN: not loaded due to errors.\n"+
		"_default/b.test/IN: bad dotted quad\n", 1)
	wantError(t, "a bad zone", err, ConfigRejected, "named would not accept this configuration: "+
		"dns_rdata_fromtext: /z/b.zone:4: near '1.2.3': bad dotted quad; "+
		"zone b.test/IN: loading from master file /z/b.zone failed: bad dotted quad; _default/b.test/IN: bad dotted quad.")
}

// Relative paths in named.conf must mean the same as for named.
func TestCheckconfDirectory(t *testing.T) {
	lines, err := Checkconf{Path: script(t, "pwd").Path}.Check(t.Context(), sameNames)
	if err != nil {
		t.Error(err)
	}
	wantLines(t, "directory", lines, []string{"/"})
}

// A broken checker is the server's problem, not the configuration's.
func TestCheckconfBroken(t *testing.T) {
	for name, tc := range map[string]struct {
		path string
		is   func(error) bool
	}{
		"missing":     {"/nonexistent/named-checkconf", isMissing},
		"wrong usage": {script(t, "echo 'usage: x' >&2; exit 1").Path, exits(1)},
		"exit 2":      {script(t, "echo hm; exit 2").Path, exits(2)},
	} {
		lines, err := Checkconf{Path: tc.path}.Check(t.Context(), sameNames, "x")
		_, refused := errors.AsType[*Error](err)
		if refused || err == nil || !tc.is(err) || lines != nil {
			t.Errorf("%s: got %q, %v", name, lines, err)
		}
	}
}

func TestCheckconfAdvisesOnAMissingFile(t *testing.T) {
	c := testConf(t)
	writeFile(t, c.Path, "include \"/nonexistent/zones.conf\";\n")
	c.Checkconf.Missing = "Run the installer again."
	err := c.Check(t.Context())
	wantError(t, "check", err, ConfigRejected, "file not found. Run the installer again.")
}
