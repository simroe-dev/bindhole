package program

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"bindhole/engine/internal/refusal"
)

const checkTimeout = 30 * time.Second

// Checkzone runs named-checkzone, which has the last word on a zone file.
type Checkzone struct {
	Path    string // the named-checkzone binary
	Account *Account
}

// Check returns an *Error if named would not load file as the zone. The notes
// are named-checkzone's other remarks, like a warning about an MX record
// without an address.
func (c Checkzone) Check(ctx context.Context, zone, file string) (notes []string, err error) {
	read := func(output string) []string { return checkNotes(output, zone, file) }
	// -k fail: by default it passes names that named refuses, like my_host.
	// -i local: else it looks up other zones' names, and hangs without a resolver.
	checkzone := Command{"named-checkzone", c.Path, c.Account}
	notes, ok, err := runCheck(ctx, checkzone, read, "-k", "fail", "-i", "local", zone, file)
	if err != nil || ok {
		return notes, err
	}
	return notes, refusal.New(refusal.ZoneRejected, "named would not load this zone: %s.", strings.Join(notes, "; "))
}

// Checkconf runs named-checkconf, which has the last word on named.conf.
type Checkconf struct {
	Path    string // the named-checkconf binary
	Account *Account
	Missing string // what to tell where a file is missing that this process may not see
}

// Check returns an *Error if named would not accept the configuration. The
// lines are named-checkconf's other output, like deprecation warnings, and with
// -l the zones; -z loads those. names replaces the paths of temporary files.
func (c Checkconf) Check(ctx context.Context, names *strings.Replacer, args ...string) (lines []string, err error) {
	read := func(output string) (lines []string) {
		for line := range strings.Lines(names.Replace(output)) {
			if line = strings.TrimSpace(line); line != "" && !checkNoise.MatchString(line) {
				lines = append(lines, line)
			}
		}
		return lines
	}
	lines, ok, err := runCheck(ctx, Command{"named-checkconf", c.Path, c.Account}, read, args...)
	if err != nil || ok {
		return lines, err
	}
	return lines, c.rejected(strings.Join(lines, "; "))
}

func (c Checkconf) rejected(output string) error {
	advice := ""
	if c.Missing != "" && strings.Contains(output, "file not found") {
		advice = " " + c.Missing
	}
	return refusal.New(refusal.ConfigRejected, "named would not accept this configuration: %s.%s", output, advice)
}

func runCheck(
	ctx context.Context, check Command, read func(string) []string, args ...string,
) (notes []string, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := check.Cmd(ctx, args...)
	cmd.Dir = "/" // as systemd does it for named, as long as there is no directory option
	out, err := cmd.Output()
	notes = read(string(out))
	if err == nil {
		return notes, true, nil
	}
	if ctx.Err() != nil {
		return nil, false, fmt.Errorf("%s: %w", check.Name, ctx.Err())
	}
	exit, isExit := errors.AsType[*exec.ExitError](err)
	if !isExit {
		return nil, false, fmt.Errorf("%s: %w", check.Name, err)
	}
	if exit.ExitCode() != 1 || notes == nil { // not a verdict on the file
		return nil, false, fmt.Errorf("%s: %w %s", check.Name, err, bytes.TrimSpace(exit.Stderr))
	}
	return notes, false, nil
}

// Noise that other lines or the exit status repeat. A "loading from" line
// matters only if the file could not be read.
var (
	checkNoise   = regexp.MustCompile(`^(OK|(zone \S+: )?(loaded serial \d+( \(DNSSEC signed\))?|not loaded due to errors\.))$`)
	checkLoading = regexp.MustCompile(`^loading from master file .* failed: `)
	checkSource  = regexp.MustCompile(`^dns_[a-z_]+: `)
)

// checkNotes replaces the file's path, which may be temporary, with "line".
func checkNotes(output, zone, file string) []string {
	var notes []string
	var loading string
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "zone "+zone+"/IN: ")
		line = checkSource.ReplaceAllString(line, "")
		if rest, ok := strings.CutPrefix(line, file+":"); ok {
			line = "line " + rest
		}
		switch {
		case line == "" || checkNoise.MatchString(line):
		case checkLoading.MatchString(line):
			loading = checkLoading.ReplaceAllString(line, "")
		default:
			notes = append(notes, line)
		}
	}
	if notes == nil && loading != "" {
		notes = []string{loading}
	}
	return notes
}
