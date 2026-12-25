package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/config"
)

// fakeSystem makes a root folder with the files and folders, where a name ending in "/" is a
// folder.
func fakeSystem(t *testing.T, names ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range names {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		if strings.HasSuffix(name, "/") {
			err = os.MkdirAll(path, 0o755)
		} else {
			err = os.WriteFile(path, nil, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func link(t *testing.T, root, name, target string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
		t.Fatal(err)
	}
}

func under(root string, names ...string) []string {
	for i, name := range names {
		names[i] = root + name
	}
	return names
}

// lines returns the values of a setting in the unit text, without the root and quotes.
func lines(unit, root, setting string) []string {
	var values []string
	for line := range strings.Lines(unit) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), setting+"="); ok {
			value = strings.ReplaceAll(strings.Trim(value, `"`), root, "")
			values = append(values, strings.TrimPrefix(value, "-"))
		}
	}
	return values
}

func wantSetting(t *testing.T, unit, root, setting string, want ...string) {
	t.Helper()
	if got := lines(unit, root, setting); !slices.Equal(got, want) {
		t.Errorf("%s: got %q, want %q", setting, got, want)
	}
}

func TestViewEmptiesEtcWhereItCan(t *testing.T) {
	root := fakeSystem(t, "/etc/bind/named.conf", "/etc/bindhole/tls/", "/etc/passwd",
		"/etc/lego/live/x/", "/etc/lego/archive/x/fullchain1.pem", "/etc/letsencrypt/",
		"/srv/dns/x.zone", "/var/lib/bindhole/", "/var/cache/bind/", "/var/log/journal/",
		"/run/named/", "/opt/other/", "/.snapshots/")
	link(t, root, "/etc/lego/live/x/fullchain.pem", "../../archive/x/fullchain1.pem")
	link(t, root, "/etc/bindhole/tls/fullchain.pem", root+"/etc/lego/live/x/fullchain.pem")
	link(t, root, "/var/run", "../run")
	needs := under(root, "/etc/bind/named.conf", "/var/cache/bind", "/srv/dns/x.zone",
		"/var/run/named", "/etc/bindhole", "/etc/bindhole/tls/fullchain.pem", "/etc/rndc.key",
		"/var/log/journal", "/usr/bin/dig")
	unit := newView(root, "Debian", needs, under(root, "/var/lib/bindhole", "/etc/bind")).unit()

	wantSetting(t, unit, root, "TemporaryFileSystem", "/var:ro", "/etc:ro", "/srv:ro")
	wantSetting(t, unit, root, "InaccessiblePaths", "/.snapshots", "/boot", "/efi", "/media",
		"/mnt", "/opt")
	// Also each folder that the certificate's links lead through, but nothing of /run.
	wantSetting(t, unit, root, "BindReadOnlyPaths", "/etc/alternatives", "/etc/bindhole",
		"/etc/group", "/etc/hosts", "/etc/ld.so.cache", "/etc/lego/archive/x",
		"/etc/lego/live/x", "/etc/letsencrypt", "/etc/localtime", "/etc/machine-id",
		"/etc/nsswitch.conf",
		"/etc/passwd", "/etc/resolv.conf", "/etc/ssl", "/srv/dns", "/var/cache/bind",
		"/var/log/journal")
	wantSetting(t, unit, root, "BindPaths", "/etc/bind", "/var/lib/bindhole")
}

func TestViewKeepsEtcForAFileRightInIt(t *testing.T) {
	root := fakeSystem(t, "/etc/named.conf", "/etc/bind/named.conf", "/etc/rndc.key",
		"/etc/openvpn/fullchain.pem", "/etc/wireguard/", "/var/named/", "/var/lib/bindhole/")
	for name, tc := range map[string]struct{ family, file string }{
		"named.conf in /etc": {"Fedora", "/etc/named.conf"},
		"a key in /etc":      {"Debian", "/etc/rndc.key"},
		"another family":     {"openSUSE", "/etc/bind/named.conf"},
	} {
		t.Run(name, func(t *testing.T) {
			needs := under(root, tc.file, "/var/named", "/etc/openvpn/fullchain.pem")
			unit := newView(root, tc.family, needs, under(root, "/var/lib/bindhole")).unit()

			wantSetting(t, unit, root, "TemporaryFileSystem", "/var:ro")
			shut := lines(unit, root, "InaccessiblePaths")
			// The certificate is in one of the key folders, so that one stays.
			if !slices.Contains(shut, "/etc/wireguard") || slices.Contains(shut, "/etc/openvpn") {
				t.Errorf("hidden: %q", shut)
			}
			wantSetting(t, unit, root, "BindReadOnlyPaths", "/var/named")
		})
	}
}

// A certificate linked into a folder that the worker's unit hides is not there for the worker.
func TestMissingCertificateSaysWhatToDo(t *testing.T) {
	root := fakeSystem(t, "/bindhole/tls/")
	for _, name := range []string{"fullchain.pem", "privkey.pem"} {
		link(t, root, "/bindhole/tls/"+name, root+"/hidden/"+name)
	}
	cfg := config.Config{TLS: true}
	_, err := loadCertificate(cfg, filepath.Join(root, "bindhole", "bindhole.conf"))
	if err == nil || !strings.Contains(err.Error(), "run the installer again") {
		t.Errorf("got %v", err)
	}
}
