package namedconf

import (
	"path/filepath"
	"strings"
)

// notRead are the statements of named.conf whose strings are no files that named reads: the
// files that it only writes, and secrets, which can start with a "/".
var notRead = map[string]bool{
	"dump-file": true, "lock-file": true, "logging": true, "memstatistics-file": true,
	"pid-file": true, "recursing-file": true, "secret": true, "secroots-file": true,
	"session-keyfile": true, "statistics-file": true,
}

// Mentioned returns the absolute paths that the configuration of named reads: its files,
// those that they include, and what they name, such as zone files and the directory of named.
func (c *Conf) Mentioned() ([]string, error) {
	root, err := loadConf(c.Path)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range root.all() {
		paths = appendPaths(append(paths, f.Path), f.statements)
	}
	return paths, nil
}

func appendPaths(paths []string, list []statement) []string {
	for _, st := range list {
		if notRead[st.keyword()] {
			continue
		}
		for _, p := range st.parts {
			paths = appendPaths(paths, p.block)
			if strings.HasPrefix(p.text, `"`) && filepath.IsAbs(p.value()) {
				paths = append(paths, p.value())
			}
		}
	}
	return paths
}
