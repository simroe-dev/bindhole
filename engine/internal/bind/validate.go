package bind

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const checkTimeout = 30 * time.Second

// Checkzone runs named-checkzone, the program that decides whether a zone file
// is good.
type Checkzone struct {
	Path string // the named-checkzone binary
}

// Check returns an *Error if named would not load the file as the content of
// the zone. The notes are what else named-checkzone has to say, like a warning
// about an MX record without an address.
func (c Checkzone) Check(ctx context.Context, zone, file string) (notes []string, err error) {
	read := func(output string) []string { return checkNotes(output, zone, file) }
	// By default, named-checkzone lets names pass that named refuses, like
	// my_host for an address. It also looks up the names of other zones, and
	// hangs if no resolver answers.
	notes, ok, err := runCheck(ctx, "named-checkzone", c.Path, read, "-k", "fail", "-i", "local", zone, file)
	if err != nil || ok {
		return notes, err
	}
	return notes, refuse(ZoneRejected, "named would not load this zone: %s.", strings.Join(notes, "; "))
}

// Checkconf runs named-checkconf, the program that decides whether named.conf is
// good.
type Checkconf struct {
	Path string // the named-checkconf binary
}

// Check returns an *Error if named would not accept the configuration. The lines
// are what else named-checkconf has to say, like a warning about an option that
// is going away. With -l, they also have the zones, and with -z it loads those.
// The names replace the paths of temporary files.
func (c Checkconf) Check(ctx context.Context, names *strings.Replacer, args ...string) (lines []string, err error) {
	read := func(output string) (lines []string) {
		for line := range strings.Lines(names.Replace(output)) {
			if line = strings.TrimSpace(line); line != "" && !checkNoise.MatchString(line) {
				lines = append(lines, line)
			}
		}
		return lines
	}
	lines, ok, err := runCheck(ctx, "named-checkconf", c.Path, read, args...)
	if err != nil || ok {
		return lines, err
	}
	return lines, refuse(ConfigRejected, "named would not accept this configuration: %s.", strings.Join(lines, "; "))
}

// runCheck runs one of the programs above and returns what matters of its output,
// and whether it finds the file good.
func runCheck(ctx context.Context, name, path string, read func(string) []string, args ...string) (notes []string, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/" // as systemd does it for named, as long as there is no directory option
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	notes = read(string(out))
	if err == nil {
		return notes, true, nil
	}
	if ctx.Err() != nil {
		return nil, false, fmt.Errorf("%s: %w", name, ctx.Err())
	}
	exit, isExit := errors.AsType[*exec.ExitError](err)
	if !isExit {
		return nil, false, fmt.Errorf("%s: %w", name, err)
	}
	if exit.ExitCode() != 1 || notes == nil { // then something else is wrong
		return nil, false, fmt.Errorf("%s: %w %s", name, err, bytes.TrimSpace(exit.Stderr))
	}
	return notes, false, nil
}

// These lines say nothing that the others or the exit status do not say, except
// for "loading from" if the file could not be read at all.
var (
	checkNoise   = regexp.MustCompile(`^(OK|(zone \S+: )?(loaded serial \d+( \(DNSSEC signed\))?|not loaded due to errors\.))$`)
	checkLoading = regexp.MustCompile(`^loading from master file .* failed: `)
	checkSource  = regexp.MustCompile(`^dns_[a-z_]+: `)
)

// checkNotes returns what matters of the output of named-checkzone. The path
// of the file becomes "line", as it can be a temporary one.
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
