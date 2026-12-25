package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/auth"
)

// The hash of "correct horse" at the lowest cost, to keep the tests fast.
const testHash = "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHRzb21lc2FsdA$bIKRw3Ua1pluirFy81fnppmR01EnUxY3hLEBwbWxBG8"

func writeConfig(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bindhole.conf")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadDefaults(t *testing.T) {
	got, err := Load(writeConfig(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Listen:   "0.0.0.0:8080",
		TLSPort:  8443,
		StateDir: "/var/lib/bindhole",
		Auth:     Auth{TokenFile: "/etc/bindhole/token", SessionTimeout: 30 * time.Minute},
		Bind: Bind{
			Rndc:      "/usr/sbin/rndc",
			Checkzone: "/usr/bin/named-checkzone",
			Checkconf: "/usr/bin/named-checkconf",
			Dig:       "/usr/bin/dig",
			Service:   "named",
			NamedConf: "/etc/bind/named.conf",
			ZoneConf:  "/etc/bind/named.conf.bindhole",
			ZoneDir:   "/etc/bind/zones",
			Serial:    "date",

			StatisticsPort: 58053,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestLoad(t *testing.T) {
	got, err := Load(writeConfig(t, `
listen = "127.0.0.1:80"
tls = true
tls_port = 443
allowed_hosts = ["ns1.example.com"]
state_dir = "/srv/bindhole"
keep_versions = 50
[auth]
password_hash = "`+testHash+`"
token_file = "/run/token"
session_timeout = "1h30m"
[bind]
rndc = "/opt/bind/rndc"
rndc_key = "/opt/bind/key"
checkzone = "/opt/bind/checkzone"
checkconf = "/opt/bind/checkconf"
dig = "/opt/bind/dig"
service = "bind9@x.service"
named_conf = "/opt/bind/named.conf"
zone_conf = "/opt/bind/my zones.conf"
zone_dir = "/srv/zones"
serial = "increment"
statistics_port = 8053
`))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Auth.PasswordHash.Matches("correct horse") {
		t.Error("the password does not match the hash from the file")
	}
	got.Auth.PasswordHash = auth.Hash{}
	want := Config{
		Listen:       "127.0.0.1:80",
		TLS:          true,
		TLSPort:      443,
		AllowedHosts: []string{"ns1.example.com"},
		StateDir:     "/srv/bindhole",
		KeepVersions: 50,
		Auth:         Auth{TokenFile: "/run/token", SessionTimeout: 90 * time.Minute},
		Bind: Bind{
			Rndc:      "/opt/bind/rndc",
			RndcKey:   "/opt/bind/key",
			Checkzone: "/opt/bind/checkzone",
			Checkconf: "/opt/bind/checkconf",
			Dig:       "/opt/bind/dig",
			Service:   "bind9@x.service",
			NamedConf: "/opt/bind/named.conf",
			ZoneConf:  "/opt/bind/my zones.conf",
			ZoneDir:   "/srv/zones",
			Serial:    "increment",

			StatisticsPort: 8053,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestGet(t *testing.T) {
	cfg, err := Load(writeConfig(t, "listen = '[::1]:80' # x\nbind.zone_dir = \"/srv/my zones\"\n[auth]\npassword_hash = \""+testHash+"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"listen":               "[::1]:80",
		"tls":                  "false",
		"tls_port":             "8443",
		"allowed_hosts":        "[]",
		"state_dir":            "/var/lib/bindhole", // the default
		"keep_versions":        "0",
		"auth.password_hash":   testHash,
		"auth.token_file":      "/etc/bindhole/token",
		"auth.session_timeout": "30m0s",
		"bind.rndc":            "/usr/sbin/rndc",
		"bind.rndc_key":        "",
		"bind.checkzone":       "/usr/bin/named-checkzone",
		"bind.checkconf":       "/usr/bin/named-checkconf",
		"bind.service":         "named",
		"bind.named_conf":      "/etc/bind/named.conf",
		"bind.zone_conf":       "/etc/bind/named.conf.bindhole",
		"bind.zone_dir":        "/srv/my zones",
		"bind.serial":          "date",
	} {
		if got, err := cfg.Get(key); err != nil || got != want {
			t.Errorf("%s: got %q, %v, want %q", key, got, err, want)
		}
	}
	for _, key := range []string{"", "auth", "zone_dir", "bind.", ".listen", "bind.zone_dir.x", "Listen"} {
		if got, err := cfg.Get(key); err == nil || got != "" {
			t.Errorf("%q: got %q, %v", key, got, err)
		}
	}
}

// The manpage must list every setting, as in: .BR serial " = \(dqdate\(dq"
func TestManpage(t *testing.T) {
	page, err := os.ReadFile("../../../installer/manpages/bindhole.8")
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range defaults().settings() {
		name := key[strings.LastIndex(key, ".")+1:]
		value = strings.TrimSuffix(value, "0s") // the manpage writes 30m, not 30m0s
		line := fmt.Sprintf(`.BR %s " = \(dq%s\(dq"`, name, strings.ReplaceAll(value, "-", `\-`))
		if value == "[]" { // a list, which has no quotes
			line = fmt.Sprintf(`.BR %s " = []"`, name)
		}
		if !strings.Contains(string(page), line+"\n") {
			t.Errorf("there is no line %s", line)
		}
	}
}

func TestLoadRejects(t *testing.T) {
	for _, tc := range []struct{ text, message string }{
		{`lisen = "127.0.0.1:8087"`, `unknown key "lisen"`},
		{`keep_versions = -1`, "keep_versions: "},
		{`allowed_hosts = ["ns1.example.com:8087"]`, "allowed_hosts: "},
		{`allowed_hosts = ["http://ns1.example.com"]`, "allowed_hosts: "},
		{`allowed_hosts = [""]`, "allowed_hosts: "},
		{"[auth]\nsession_timout = \"1h\"", `unknown key "auth.session_timout"`},
		{"[authentication]", `unknown key "authentication"`},
		{`Listen = "127.0.0.1:8087"`, `unknown key "Listen"`},
		{`listen = "8087"`, "listen: "},
		{`listen = "127.0.0.1:"`, "listen: "},
		{`listen = "127.0.0.1:0"`, "listen: "},
		{`listen = "127.0.0.1:65536"`, "listen: "},
		{`listen = "127.0.0.1:http"`, "listen: "},
		{`listen = 8087`, "listen"},
		{`tls_port = 0`, "tls_port: "},
		{`tls_port = 65536`, "tls_port"},
		{"listen = \"127.0.0.1:8443\"\ntls = true", "tls_port: must differ"},
		{`trusted_proxies = ["proxy"]`, "trusted_proxies: "},
		{`hsts = true`, "hsts: "},
		{"tls = true\nhsts = true", "hsts: "},                        // on port 8443, where browsers would not go
		{"[auth]\nsession_timeout = 1800", "auth.session_timeout: "}, // 1800 ns
		{"[auth]\nsession_timeout = \"59s\"", "auth.session_timeout: "},
		{"[auth]\nsession_timeout = \"25h\"", "auth.session_timeout: "},
		{"[auth]\ntoken_file = \"token\"", "auth.token_file: "},
		{"[auth]\ntoken_file = \"\"", "auth.token_file: "},
		{"[bind]\nrndc = \"rndc\"", "bind.rndc: "},
		{"[bind]\nrndc_key = \"rndc.key\"", "bind.rndc_key: "},
		{"[bind]\ncheckzone = \"named-checkzone\"", "bind.checkzone: "},
		{"[bind]\ncheckconf = \"named-checkconf\"", "bind.checkconf: "},
		{"[bind]\nservice = \"\"", `bind.service: "" is not the name of a systemd unit`},
		{"[bind]\nservice = \"--now\"", "bind.service: "},
		{"[bind]\nservice = \"a b\"", "bind.service: "},
		{"[bind]\nnamed_conf = \"named.conf\"", "bind.named_conf: "},
		{"[bind]\nzone_conf = \"\"", "bind.zone_conf: "},
		{"[bind]\nzone_dir = \"\"", "bind.zone_dir: "},
		// These would end up in named.conf, between quotes.
		{"[bind]\nzone_dir = '/zones\"; };'", `bind.zone_dir: "/zones\"; };" has a character that does not work in named.conf`},
		{"[bind]\nzone_dir = '/zones\\'", "bind.zone_dir: "},
		{"[bind]\nzone_dir = \"/zones\\n\"", "bind.zone_dir: "},
		{"[bind]\nzone_conf = \"/etc/*.conf\"", "bind.zone_conf: "}, // a pattern
		{"[bind]\nzone_conf = \"/etc/a?\"", "bind.zone_conf: "},
		{"[bind]\nzone_conf = \"/etc/[a]\"", "bind.zone_conf: "},
		{"[bind]\nserial = \"\"", `bind.serial: must be "date" or "increment"`},
		{"[bind]\nserial = \"Date\"", "bind.serial: "},
		{`state_dir = "state"`, "state_dir: "},
		{"[auth]\npassword_hash = \"hunter2\"", `"auth.password_hash"): not an argon2id hash`},
		{"listen = ", "toml: line 1"},
	} {
		path := writeConfig(t, tc.text)
		_, err := Load(path)
		if err == nil {
			t.Errorf("%q was accepted", tc.text)
			continue
		}
		// Exemption: compares message text, which must name the file and the mistake,
		// and must not repeat a password.
		if !strings.HasPrefix(err.Error(), path+": ") || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%q: the error is %q, want the path and %q", tc.text, err, tc.message)
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error repeats a plain-text password: %v", err)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got error %v", err)
	}
}

// `make dev-engine` uses these files, and nothing else would notice if a change
// of the config keys broke them.
func TestDevConfig(t *testing.T) {
	// A copy, as `make dev-engine` makes one too: Load refuses a file that others can change,
	// such as one in a checkout of another user.
	data, err := os.ReadFile("../../../dev/bindhole.dev.toml")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bindhole.conf")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Auth.PasswordHash.Matches("bindhole") {
		t.Error(`the dev password is not "bindhole" any more, as docs/development.md says`)
	}
	conf, err := os.ReadFile("../../../dev/named.conf")
	if want := "\ninclude \"" + cfg.Bind.ZoneConf + "\";\n"; err != nil || !strings.Contains(string(conf), want) {
		t.Errorf("dev/named.conf does not have the line %s: %v", want, err)
	}
}

// Whoever can change the file can have root run any program.
func TestLoadRefusesOthersFile(t *testing.T) {
	path := writeConfig(t, "")
	for _, mode := range []os.FileMode{0o620, 0o602, 0o666} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "others than root can change this file") {
			t.Errorf("%o: got %v", mode, err)
		}
	}
}
