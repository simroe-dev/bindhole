package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bindhole/engine/internal/config"
	"bindhole/engine/internal/namedconf"
)

// The folders of the system that bindholed-worker.service hides from the worker, as they hold
// what others keep there. /etc is emptied too where it can be.
var (
	emptied = []string{"/var"} // but for what is bound in
	// closed are hidden unless something is needed there. openSUSE keeps old copies of the
	// system in /.snapshots, with its keys.
	closed = []string{"/.snapshots", "/boot", "/efi", "/media", "/mnt", "/opt", "/srv"}
	// keyFolders have keys and passwords of other services, where /etc stays visible.
	keyFolders = []string{
		"/etc/NetworkManager/system-connections", "/etc/ipsec.d", "/etc/openvpn", "/etc/ppp",
		"/etc/sssd", "/etc/wireguard",
	}
	// systemFiles are what programs need of an emptied /etc. /etc/letsencrypt is there as
	// well, so that a certificate of certbot can be linked at any time.
	systemFiles = []string{
		"/etc/letsencrypt",
		"/etc/alternatives", "/etc/group", "/etc/hosts", "/etc/ld.so.cache", "/etc/localtime",
		"/etc/machine-id", "/etc/nsswitch.conf", "/etc/passwd", "/etc/resolv.conf", "/etc/ssl",
	}
)

// unitView prints what bindholed-worker.service hides from the worker, and what of it the
// worker still sees, on a system of the family, like Debian.
func unitView(configPath, family string) job {
	return func(_ context.Context, cfg config.Config, out io.Writer) error {
		mentioned, err := (&namedconf.Conf{Path: cfg.Bind.NamedConf}).Mentioned()
		if err != nil {
			return err
		}
		needs := append(mentioned, configured(cfg, configPath)...)
		_, err = io.WriteString(out, newView("", family, needs, writable(cfg)).unit())
		return err
	}
}

// configured are the files that the settings make the worker read, and the journal.
func configured(cfg config.Config, configPath string) []string {
	confDir := filepath.Dir(cfg.Bind.NamedConf)
	paths := []string{
		filepath.Dir(configPath), cfg.Auth.TokenFile, cfg.Bind.Rndc, cfg.Bind.Checkzone,
		cfg.Bind.Checkconf, cfg.Bind.Dig, cfg.Bind.RndcKey, "/var/log/journal",
		// What rndc reads without a key in bindhole.conf.
		filepath.Join(confDir, "rndc.conf"), filepath.Join(confDir, "rndc.key"),
		"/etc/rndc.conf", "/etc/rndc.key",
	}
	if cfg.TLS {
		files := certFiles(configPath)
		paths = append(paths, files.Cert, files.Key)
	}
	return paths
}

// writable are the folders that the worker writes in, as in write_paths of the installer.
func writable(cfg config.Config) []string {
	paths := []string{cfg.StateDir, cfg.Bind.ZoneDir}
	for _, conf := range []string{cfg.Bind.NamedConf, cfg.Bind.ZoneConf} {
		if dir := filepath.Dir(conf); dir != "/etc" {
			paths = append(paths, dir)
		}
	}
	return paths
}

// view is what the worker sees of the folders that its unit hides.
type view struct {
	root     string // of the system, "" but in tests
	emptyEtc bool
	needs    []string // what the worker reads, also where nothing is hidden
	read     []string // what is bound back into hidden folders
	write    []string
}

// newView decides what a worker sees that reads needs and writes in the folders of writable.
func newView(root, family string, needs, writable []string) view {
	v := view{root: root}
	var read, write []string
	for _, path := range writable {
		write = append(write, chain(path)...)
	}
	for _, path := range needs {
		for _, hop := range chain(path) {
			if bound, ok := v.bindable(hop); ok {
				read = append(read, bound)
			}
		}
	}
	// A mount of a single file goes stale once the file is replaced, as bindhole does with
	// named.conf. So /etc stays visible where such a file is needed.
	v.emptyEtc = family == "Debian" && !slices.ContainsFunc(read, v.isFileInEtc)
	if v.emptyEtc {
		for _, file := range systemFiles {
			read = append(read, root+file)
		}
	}
	v.needs = slices.Clone(read)
	v.read = outermost(v.hidden(read), write)
	v.write = outermost(v.hidden(write), nil)
	return v
}

// chain returns path and where its symlinks lead.
func chain(path string) []string {
	if path == "" {
		return nil
	}
	paths := []string{path}
	hop := path
	for range 40 {
		target, err := os.Readlink(hop)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(hop), target)
		}
		hop = target
		paths = append(paths, hop)
	}
	if real, err := filepath.EvalSymlinks(path); err == nil && real != hop {
		paths = append(paths, real)
	}
	return paths
}

// bindable returns what to bind so that the worker sees path: its folder, or the file itself
// where the folder has what many others keep, like /etc.
func (v view) bindable(path string) (string, bool) {
	if v.isRuntime(path) {
		return "", false // the unit binds what it needs of /run itself
	}
	info, err := os.Stat(path)
	bound := path
	if err != nil || !info.IsDir() {
		if parent := filepath.Dir(path); !v.isShared(parent) {
			bound = parent
		} else if err != nil {
			return "", false
		}
	}
	real, err := filepath.EvalSymlinks(bound)
	return bound, err == nil && !v.isRuntime(real) && !v.isShared(real)
}

func (v view) isShared(dir string) bool {
	shared := []string{"", "/etc", "/home", "/root", "/run", "/var"}
	return slices.ContainsFunc(shared, func(s string) bool {
		return dir == filepath.Clean(v.root+"/"+s)
	})
}

func (v view) isRuntime(path string) bool {
	return slices.ContainsFunc([]string{"/dev", "/proc", "/run", "/sys"}, func(dir string) bool {
		return within(path, v.root+dir)
	})
}

func (v view) isFileInEtc(path string) bool {
	info, err := os.Stat(path)
	return filepath.Dir(path) == v.root+"/etc" && err == nil && !info.IsDir()
}

// hidden keeps the paths that are in folders that the unit hides.
func (v view) hidden(paths []string) []string {
	tops := slices.Concat(emptied, closed)
	if v.emptyEtc {
		tops = append(tops, "/etc")
	}
	return slices.DeleteFunc(paths, func(path string) bool {
		return !slices.ContainsFunc(tops, func(top string) bool { return within(path, v.root+top) })
	})
}

// outermost sorts paths, and drops those that are within another one or within cover.
func outermost(paths, cover []string) []string {
	slices.Sort(paths)
	var kept []string
	for _, path := range paths {
		in := func(dir string) bool { return within(path, dir) }
		if !slices.ContainsFunc(kept, in) && !slices.ContainsFunc(cover, in) {
			kept = append(kept, path)
		}
	}
	return kept
}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+"/")
}

// unit writes the view as settings of the unit.
func (v view) unit() string {
	var b strings.Builder
	empty := slices.Clone(emptied)
	if v.emptyEtc {
		empty = append(empty, "/etc")
	}
	var shut []string
	for _, dir := range closed {
		if v.binds(v.root + dir) {
			empty = append(empty, dir)
		} else {
			shut = append(shut, dir)
		}
	}
	for _, dir := range empty {
		fmt.Fprintf(&b, "TemporaryFileSystem=%s:ro\n", v.root+dir)
	}
	if !v.emptyEtc {
		for _, dir := range keyFolders {
			if !v.needsWithin(v.root + dir) {
				shut = append(shut, dir)
			}
		}
	}
	for _, dir := range shut {
		fmt.Fprintf(&b, "InaccessiblePaths=-%s\n", v.root+dir)
	}
	bindLines(&b, "BindReadOnlyPaths", v.read)
	bindLines(&b, "BindPaths", v.write)
	return b.String()
}

// binds reports whether something is bound into dir.
func (v view) binds(dir string) bool {
	return slices.ContainsFunc(append(slices.Clone(v.read), v.write...), func(path string) bool {
		return within(path, dir)
	})
}

// needsWithin reports whether the worker needs something that is in dir.
func (v view) needsWithin(dir string) bool {
	return slices.ContainsFunc(v.needs, func(path string) bool { return within(path, dir) })
}

func bindLines(b *strings.Builder, setting string, paths []string) {
	for _, path := range paths {
		if strings.ContainsAny(path, ":\"\\\n") {
			fmt.Fprintf(b, "# The worker cannot see %q, as systemd cannot bind it.\n", path)
			continue
		}
		fmt.Fprintf(b, "%s=\"-%s\"\n", setting, strings.ReplaceAll(path, "%", "%%"))
	}
}
