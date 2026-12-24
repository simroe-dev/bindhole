package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/safefile"
)

// change is an edit of bindhole.conf: what it does to the settings, and the
// same to the text.
type change struct {
	settings func(*Config)
	text     func(string) string
	refused  string // for a layout that the text edit cannot handle
}

// save keeps the admin's comments and layout.
func save(path string, c change) error {
	// Renaming a file over a symlink would replace the link, not its target.
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	want, err := parse(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	c.settings(&want)

	// The edit knows lines, not TOML: keep it only if a reload shows no other
	// change.
	edited := c.text(string(data))
	if got, err := parse([]byte(edited)); err != nil || !reflect.DeepEqual(got, want) {
		return fmt.Errorf("%s: %s", path, c.refused)
	}
	return safefile.Replace(path, edited, safefile.Private) // it holds the password hash
}

// SavePasswordHash changes only the line with the hash of the role.
func SavePasswordHash(path string, role auth.Role, hash auth.Hash) error {
	key := "password_hash"
	set := func(c *Config) { c.Auth.PasswordHash = hash }
	if role == auth.Viewer {
		key = "viewer_password_hash"
		set = func(c *Config) { c.Auth.ViewerHash = hash }
	}
	return save(path, change{
		settings: set,
		text:     func(text string) string { return setPasswordHash(text, key, hash.String()) },
		refused:  "cannot change the password hash in this layout: put " + key + " on a line of its own under [auth]",
	})
}

// SaveWeb changes only the lines of listen, tls and tls_port.
func SaveWeb(path string, web Config) error {
	return save(path, change{
		settings: func(c *Config) { c.Listen, c.TLS, c.TLSPort = web.Listen, web.TLS, web.TLSPort },
		text: func(text string) string {
			// Added lines go right after listen, so tls ends up first.
			text = setKey(text, "listen", fmt.Sprintf("%q", web.Listen))
			text = setKey(text, "tls_port", fmt.Sprint(web.TLSPort))
			return setKey(text, "tls", fmt.Sprint(web.TLS))
		},
		refused: "cannot change the web settings in this layout: put listen, tls and tls_port on lines of their own, before the first table",
	})
}

var (
	tableLine  = regexp.MustCompile(`^\s*\[`)
	authLine   = regexp.MustCompile(`^\s*\[\s*auth\s*\]`)
	dottedKey  = regexp.MustCompile(`(?m)^\s*auth\s*\.`)
	listenLine = regexp.MustCompile(`^\s*listen\s*=`)
)

// setPasswordHash may return text unchanged: save checks the result.
func setPasswordHash(text, key, hash string) string {
	hashLine := regexp.MustCompile(`^(\s*` + key + `\s*=\s*)(?:"[^"]*"|'[^']*')`)
	value := `"` + hash + `"`
	lines := strings.SplitAfter(text, "\n")
	header := -1
	for i, line := range lines {
		if tableLine.MatchString(line) {
			if header >= 0 {
				break // the table after [auth]
			}
			if authLine.MatchString(line) {
				header = i
			}
		} else if m := hashLine.FindStringSubmatch(line); m != nil && header >= 0 {
			lines[i] = m[1] + value + line[len(m[0]):]
			return strings.Join(lines, "")
		}
	}
	entry := key + " = " + value + "\n"
	if header < 0 {
		// TOML forbids [auth] next to keys like auth.token_file, though the
		// parser allows it today.
		if dottedKey.MatchString(text) {
			return text
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		return text + "\n[auth]\n" + entry
	}
	if !strings.HasSuffix(lines[header], "\n") {
		lines[header] += "\n"
	}
	lines[header] += entry
	return strings.Join(lines, "")
}

// setKey sets a key that is before the first table, to a value in TOML. A new
// line goes after listen, or else before the first table.
func setKey(text, key, value string) string {
	// The parts before and after the value stay, with a comment of the line.
	set := regexp.MustCompile(`^(\s*` + key + `\s*=\s*)(?:"[^"]*"|'[^']*'|[^#\r\n]*?)` +
		`([ \t]*(?:#[^\r\n]*)?\r?\n?)$`)
	lines := strings.SplitAfter(text, "\n")
	at := 0
	for ; at < len(lines) && !tableLine.MatchString(lines[at]); at++ {
		if m := set.FindStringSubmatch(lines[at]); m != nil {
			lines[at] = m[1] + value + m[2]
			return strings.Join(lines, "")
		}
	}
	if i := slices.IndexFunc(lines[:at], listenLine.MatchString); i >= 0 {
		at = i + 1
	}
	before := strings.Join(lines[:at], "")
	if before != "" && !strings.HasSuffix(before, "\n") {
		before += "\n"
	}
	return before + key + " = " + value + "\n" + strings.Join(lines[at:], "")
}
