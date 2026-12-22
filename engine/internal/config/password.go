package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
)

// SavePasswordHash writes a new auth.password_hash to the config file. It
// changes that one line, so the comments and the layout stay as they are.
func SavePasswordHash(path string, hash auth.Hash) error {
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
	want.Auth.PasswordHash = hash

	// The edit knows lines, not TOML. So load the result, and only keep it if
	// the new hash is the one thing that changed.
	edited := setPasswordHash(string(data), hash.String())
	if got, err := parse([]byte(edited)); err != nil || !reflect.DeepEqual(got, want) {
		return fmt.Errorf("%s: cannot change the password hash in this layout: put password_hash on a line of its own under [auth]", path)
	}
	return replaceFile(path, edited)
}

var (
	tableLine = regexp.MustCompile(`^\s*\[`)
	authLine  = regexp.MustCompile(`^\s*\[\s*auth\s*\]`)
	hashLine  = regexp.MustCompile(`^(\s*password_hash\s*=\s*)(?:"[^"]*"|'[^']*')`)
	dottedKey = regexp.MustCompile(`(?m)^\s*auth\s*\.`)
)

// setPasswordHash returns text with the new hash, or text as it is if it does
// not know how to edit it.
func setPasswordHash(text, hash string) string {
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
	entry := "password_hash = " + value + "\n"
	if header < 0 {
		// TOML forbids an [auth] table next to keys like auth.token_file. The
		// parser lets it pass today, but that is nothing to rely on.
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

// replaceFile puts new content in place in one step, so that a crash leaves
// either the old file or the new one. The new file has mode 0600, as it holds
// the password hash.
func replaceFile(path, content string) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".bindhole-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.WriteString(content); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return bind.SyncDir(filepath.Dir(path))
}
