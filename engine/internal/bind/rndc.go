// Package bind controls the local BIND server, and edits its zone files and
// named.conf.
package bind

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// named answers a status request at once, but reads its whole configuration
// before it answers the other commands. rndc itself gives up after 60 seconds,
// and systemd after 90 when a service does not start.
const (
	statusTimeout  = 5 * time.Second
	reloadTimeout  = 65 * time.Second
	restartTimeout = 100 * time.Second
)

// Rndc runs the rndc command.
type Rndc struct {
	Path string // the rndc binary
	Key  string // key file, empty for rndc's own default
}

// Status is the part of `rndc status` that bindhole uses.
type Status struct {
	Version        string    `json:"version"`
	ConfigFile     string    `json:"config_file"`
	BootTime       time.Time `json:"boot_time,omitzero"`
	LastConfigured time.Time `json:"last_configured,omitzero"`
	Zones          int       `json:"zones"`           // all of them
	AutomaticZones int       `json:"automatic_zones"` // the built-in ones among them
	// LastReload is how the last reload or reconfig went: "done",
	// "in progress" or "failed". After a failure named goes on with the
	// configuration it had before.
	LastReload string `json:"last_reload"`
}

// Status asks named for its status.
func (r Rndc) Status(ctx context.Context) (Status, error) {
	out, err := r.run(ctx, statusTimeout, "status")
	if err != nil {
		return Status{}, err
	}
	return parseStatus(out), nil
}

// Reload makes named read its configuration and all zones again.
func (r Rndc) Reload(ctx context.Context) error {
	_, err := r.run(ctx, reloadTimeout, "reload")
	return err
}

// Reconfig makes named read its configuration again and load new zones, but
// leaves the existing zones alone.
func (r Rndc) Reconfig(ctx context.Context) error {
	_, err := r.run(ctx, reloadTimeout, "reconfig")
	return err
}

func (r Rndc) run(ctx context.Context, timeout time.Duration, command string) (string, error) {
	args := []string{command}
	if r.Key != "" {
		args = []string{"-k", r.Key, command}
	}
	return run(ctx, timeout, "rndc "+command, r.Path, args...)
}

// Service is the unit of systemd that runs named.
type Service struct {
	Systemctl string // the systemctl binary
	Unit      string // like named
}

// Restart stops named and starts it again, which rndc cannot do. If named does
// not accept its configuration, it does not come back.
func (s Service) Restart(ctx context.Context) error {
	_, err := run(ctx, restartTimeout, "systemctl restart", s.Systemctl, "restart", s.Unit)
	return err
}

var errNoAnswer = errors.New("no answer from named")

// run returns what a command prints to stdout. Stderr stays apart because rndc
// also uses it for warnings when all is well.
func run(ctx context.Context, timeout time.Duration, name, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second // do not wait for a child that outlives the command
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("%s: %w", name, errNoAnswer)
	}
	if message := oneLine(stderr.String()); message != "" {
		return "", errors.New(message)
	}
	return "", fmt.Errorf("%s: %w", name, err)
}

// oneLine joins the lines of an error message. rndc prints some as a list with
// asterisks.
func oneLine(message string) string {
	var words []string
	for line := range strings.Lines(message) {
		line = strings.TrimPrefix(strings.TrimSpace(line), "* ")
		words = append(words, strings.Fields(line)...)
	}
	return strings.Join(words, " ")
}

// parseStatus reads the output of `rndc status`. The set of lines depends on
// the version of BIND, so it skips unknown lines and accepts missing ones.
func parseStatus(output string) Status {
	st := Status{LastReload: "done"}
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		// There is only such a line while a reload runs or after it failed.
		if state, ok := strings.CutPrefix(line, "reload/reconfig "); ok {
			st.LastReload = state
			continue
		}
		key, value, _ := strings.Cut(line, ": ")
		switch key {
		case "version":
			st.Version, _, _ = strings.Cut(value, " <id:")
		case "configuration file":
			st.ConfigFile = value
		case "boot time":
			st.BootTime = parseTime(value)
		case "last configured":
			st.LastConfigured = parseTime(value)
		case "number of zones":
			fmt.Sscanf(value, "%d (%d automatic)", &st.Zones, &st.AutomaticZones)
		}
	}
	return st
}

// parseTime returns the zero time for a value it cannot read.
func parseTime(value string) time.Time {
	t, _ := time.Parse("Mon, 02 Jan 2006 15:04:05 GMT", value)
	return t
}
