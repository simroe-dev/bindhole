package program

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeRndc returns an Rndc that runs testdata/fake-rndc.sh, and a function
// that returns the arguments of the last call.
func fakeRndc(t *testing.T, env map[string]string) (Rndc, func() []string) {
	t.Helper()
	path, err := filepath.Abs("../bind/testdata/fake-rndc.sh")
	if err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKE_RNDC_ARGS", args)
	for key, value := range env {
		t.Setenv("FAKE_RNDC_"+key, value)
	}
	return Rndc{Path: path}, func() []string {
		data, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
}

func TestStatus(t *testing.T) {
	// The files are real output of the BIND in Debian 12 and 13.
	for _, tc := range []struct {
		file string
		want Status
	}{
		{"../bind/testdata/rndc-status-9.18.txt", Status{
			Version:        "BIND 9.18.49-1~deb12u3-Debian (Extended Support Version)",
			ConfigFile:     "/etc/bind/named.conf",
			BootTime:       time.Date(2026, 12, 15, 12, 24, 8, 0, time.UTC),
			LastConfigured: time.Date(2026, 12, 15, 12, 24, 8, 0, time.UTC),
			Zones:          103,
			AutomaticZones: 98,
			LastReload:     "done",
		}},
		{"../bind/testdata/rndc-status-9.20.txt", Status{
			Version:        "BIND 9.20.30-1~deb13u1-Debian (Stable Release)",
			ConfigFile:     "/etc/bind/named.conf",
			BootTime:       time.Date(2026, 12, 15, 12, 24, 7, 0, time.UTC),
			LastConfigured: time.Date(2026, 12, 15, 12, 24, 7, 0, time.UTC),
			Zones:          101,
			AutomaticZones: 100,
			LastReload:     "done",
		}},
		{"../bind/testdata/rndc-status-reload-failed.txt", Status{
			Version:        "BIND 9.20.30-1~deb13u1-Debian (Stable Release)",
			ConfigFile:     "/etc/bind/named.conf",
			BootTime:       time.Date(2026, 12, 15, 12, 24, 7, 0, time.UTC),
			LastConfigured: time.Date(2026, 12, 15, 12, 24, 7, 0, time.UTC),
			Zones:          101,
			AutomaticZones: 100,
			LastReload:     "failed",
			QueryLogging:   true,
		}},
	} {
		// rndc prints warnings to stderr even if all is well.
		rndc, args := fakeRndc(t, map[string]string{"STDOUT": tc.file, "STDERR": "../bind/testdata/rndc-wrong-key.txt"})
		got, err := rndc.Status(t.Context())
		if err != nil {
			t.Errorf("%s: %v", tc.file, err)
		}
		if got != tc.want {
			t.Errorf("%s:\ngot  %+v\nwant %+v", tc.file, got, tc.want)
		}
		if a := args(); len(a) != 1 || a[0] != "status" {
			t.Errorf("rndc ran with %q", a)
		}
	}
}

func TestParseStatusSkipsWhatItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		output string
		want   Status
	}{
		{"", Status{LastReload: "done"}},
		{"number of zones: many\nboot time: yesterday\n\nsome new line\n: \n", Status{LastReload: "done"}},
		{"reload/reconfig in progress\nnumber of zones: 7", Status{LastReload: "in progress", Zones: 7}},
		{"version: BIND 9.18.49 (ESV) <id:abc> (hidden)\n", Status{LastReload: "done", Version: "BIND 9.18.49 (ESV)"}},
	} {
		if got := parseStatus(tc.output); got != tc.want {
			t.Errorf("%q:\ngot  %+v\nwant %+v", tc.output, got, tc.want)
		}
	}
}

func TestReloadAndReconfig(t *testing.T) {
	rndc, args := fakeRndc(t, nil)
	// No shell is involved, so a strange path is still just one argument.
	rndc.Key = "/tmp/my key; touch $(id) 'x"
	if err := rndc.Reload(t.Context()); err != nil {
		t.Error(err)
	}
	if got, want := args(), []string{"-k", rndc.Key, "reload"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("rndc ran with %q, want %q", got, want)
	}
	if err := rndc.Reconfig(t.Context()); err != nil {
		t.Error(err)
	}
	if got, want := args(), []string{"-k", rndc.Key, "reconfig"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("rndc ran with %q, want %q", got, want)
	}
}

func TestSetQueryLog(t *testing.T) {
	rndc, args := fakeRndc(t, nil)
	for _, enabled := range []bool{true, false} {
		if err := rndc.SetQueryLog(t.Context(), QueryLog{Enabled: enabled}); err != nil {
			t.Error(err)
		}
		want := []string{"querylog", map[bool]string{true: "on", false: "off"}[enabled]}
		if got := args(); !slices.Equal(got, want) {
			t.Errorf("rndc ran with %q, want %q", got, want)
		}
	}
}

func TestRndcFails(t *testing.T) {
	rndc, _ := fakeRndc(t, map[string]string{"STDERR": "../bind/testdata/rndc-wrong-key.txt", "EXIT": "1"})
	want := "rndc: connection to remote host closed. This may indicate that the remote server is using an older " +
		"version of the command protocol, this host is not authorized to connect, the clocks are not synchronized, " +
		"the key signing algorithm is incorrect or the key is invalid."
	// Exemption: compares message text, as rndc's own words are what the user is shown.
	if err := rndc.Reload(t.Context()); err == nil || err.Error() != want {
		t.Errorf("got  %v\nwant %s", err, want)
	}
	if st, err := rndc.Status(t.Context()); err == nil || st != (Status{}) {
		t.Errorf("got %+v, %v", st, err)
	}
}

func TestRndcFailsSilently(t *testing.T) {
	rndc, _ := fakeRndc(t, map[string]string{"EXIT": "3"})
	err := rndc.Reload(t.Context())
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 3 {
		t.Errorf("got %v", err)
	}
}

func TestRndcMissing(t *testing.T) {
	err := Rndc{Path: "/nonexistent/rndc"}.Reload(t.Context())
	failed, ok := errors.AsType[*fs.PathError](err)
	if !ok || failed.Path != "/nonexistent/rndc" || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestRndcHangs(t *testing.T) {
	rndc, _ := fakeRndc(t, map[string]string{"HANG": "1"})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := rndc.Status(ctx)
	if !errors.Is(err, ErrNoAnswer) {
		t.Errorf("got %v", err)
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("it took %v to give up", took)
	}
}

func TestRestart(t *testing.T) {
	rndc, args := fakeRndc(t, nil) // does for systemctl, too
	s := Service{Systemctl: rndc.Path, Unit: "named"}
	if err := s.Restart(t.Context()); err != nil {
		t.Error(err)
	}
	if got, want := args(), []string{"restart", "named"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("systemctl ran with %q, want %q", got, want)
	}

	// This is what systemctl says if named does not come back.
	path := filepath.Join(t.TempDir(), "stderr")
	if err := os.WriteFile(path, []byte("Job for named.service failed because the control process exited with error code.\n"+
		"See \"systemctl status named.service\" and \"journalctl -xeu named.service\" for details.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_RNDC_STDERR", path)
	t.Setenv("FAKE_RNDC_EXIT", "1")
	want := "Job for named.service failed because the control process exited with error code. " +
		"See \"systemctl status named.service\" and \"journalctl -xeu named.service\" for details."
	// Exemption: compares message text, as systemd's words are what the user is shown.
	if err := s.Restart(t.Context()); err == nil || err.Error() != want {
		t.Errorf("got  %v\nwant %s", err, want)
	}
}
