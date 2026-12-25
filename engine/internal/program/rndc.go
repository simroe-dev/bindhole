package program

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// named answers status at once, but other commands only after reading its whole
// configuration. By default rndc gives up after 60s, and systemd after at most
// 90s if a service does not start.
const (
	statusTimeout  = 5 * time.Second
	reloadTimeout  = 65 * time.Second
	restartTimeout = 100 * time.Second
)

// Rndc controls named through the rndc command.
type Rndc struct {
	Path    string // the rndc binary
	Key     string // key file, empty for rndc's own default
	Account *Account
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
	// QueryLogging says whether named logs each query.
	QueryLogging bool `json:"query_logging"`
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

// ReloadZone makes named read the file of one zone again.
func (r Rndc) ReloadZone(ctx context.Context, zone string) error {
	_, err := r.run(ctx, reloadTimeout, "reload", zone)
	return err
}

// Reconfig makes named read its configuration again and load new zones, but
// leaves the existing zones alone.
func (r Rndc) Reconfig(ctx context.Context) error {
	_, err := r.run(ctx, reloadTimeout, "reconfig")
	return err
}

// QueryLog is the setting of the query log.
type QueryLog struct {
	Enabled bool `json:"enabled"`
}

// SetQueryLog turns the query log on or off until named restarts.
func (r Rndc) SetQueryLog(ctx context.Context, want QueryLog) error {
	state := "off"
	if want.Enabled {
		state = "on"
	}
	_, err := r.run(ctx, reloadTimeout, "querylog", state)
	return err
}

func (r Rndc) run(ctx context.Context, timeout time.Duration, command ...string) (string, error) {
	var args []string
	if r.Key != "" {
		args = []string{"-k", r.Key}
	}
	rndc := Command{"rndc " + command[0], r.Path, r.Account}
	return Run(ctx, timeout, rndc, append(args, command...)...)
}

// Service is the unit of systemd that runs named.
type Service struct {
	Systemctl string
	Unit      string // like named
}

// Restart does what rndc cannot. A named that rejects its configuration does
// not come back.
func (s Service) Restart(ctx context.Context) error {
	systemctl := Command{"systemctl restart", s.Systemctl, nil}
	_, err := Run(ctx, restartTimeout, systemctl, "restart", s.Unit)
	return err
}

// ErrNoAnswer says that a program did not finish in time.
var ErrNoAnswer = errors.New("no answer from named")

// Run runs a command and returns its output. It keeps stderr apart, as rndc also warns there
// when all is well.
func Run(ctx context.Context, timeout time.Duration, what Command, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := what.Cmd(ctx, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("%s: %w", what.Name, ErrNoAnswer)
	}
	if message := oneLine(stderr.String()); message != "" {
		return "", errors.New(message)
	}
	return "", fmt.Errorf("%s: %w", what.Name, err)
}

// oneLine also drops the asterisks of the lists in some errors of rndc.
func oneLine(message string) string {
	var words []string
	for line := range strings.Lines(message) {
		line = strings.TrimPrefix(strings.TrimSpace(line), "* ")
		words = append(words, strings.Fields(line)...)
	}
	return strings.Join(words, " ")
}

// parseStatus tolerates missing and unknown lines, which vary with BIND.
func parseStatus(output string) Status {
	st := Status{LastReload: "done"}
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		// There is only such a line while a reload runs or after it failed.
		if state, ok := strings.CutPrefix(line, "reload/reconfig "); ok {
			st.LastReload = state
			continue
		}
		if state, ok := strings.CutPrefix(line, "query logging is "); ok {
			st.QueryLogging = state == "ON"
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

// parseTime leaves unreadable times zero, so that the JSON omits them.
func parseTime(value string) time.Time {
	t, _ := time.Parse("Mon, 02 Jan 2006 15:04:05 GMT", value)
	return t
}
