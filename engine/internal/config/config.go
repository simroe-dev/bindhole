// Package config loads bindhole.conf and saves changes of it.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/safefile"
)

// DefaultPath is where the installer puts the config file.
const DefaultPath = "/etc/bindhole/bindhole.conf"

// Config is bindhole.conf; keys that it leaves out keep their defaults.
type Config struct {
	Listen       string   `toml:"listen"`        // host:port of the web UI and the API
	TLS          bool     `toml:"tls"`           // serve them with TLS, at tls_port
	TLSPort      uint16   `toml:"tls_port"`      // listen then only redirects to it
	HSTS         bool     `toml:"hsts"`          // browsers must use TLS for this name
	AllowedHosts []string `toml:"allowed_hosts"` // more names that logins may use
	// TrustedProxies are the addresses or networks of proxies that say who the client is.
	TrustedProxies []string `toml:"trusted_proxies"`
	StateDir       string   `toml:"state_dir"`     // has the backups of changed files
	KeepVersions   int      `toml:"keep_versions"` // newest backups of each file that stay; 0: all
	Auth           Auth     `toml:"auth"`
	Bind           Bind     `toml:"bind"`
}

// Auth is the [auth] table.
type Auth struct {
	PasswordHash   auth.Hash     `toml:"password_hash"`        // empty: no web login
	ViewerHash     auth.Hash     `toml:"viewer_password_hash"` // for a login that changes nothing
	TokenFile      string        `toml:"token_file"`           // created if missing
	RemoteToken    bool          `toml:"remote_token"`         // the token also works from other hosts
	SessionTimeout time.Duration `toml:"session_timeout"`      // of an unused session
}

// Bind is the [bind] table.
type Bind struct {
	Rndc      string `toml:"rndc"`
	RndcKey   string `toml:"rndc_key"` // for rndc -k, empty: rndc's own default
	Checkzone string `toml:"checkzone"`
	Checkconf string `toml:"checkconf"`
	Dig       string `toml:"dig"`     // asks named what it answers
	Service   string `toml:"service"` // the systemd unit of named
	User      string `toml:"user"`    // of named; empty: named or bind
	NamedConf string `toml:"named_conf"`
	ZoneConf  string `toml:"zone_conf"` // has the zone statements of bindhole
	ZoneDir   string `toml:"zone_dir"`
	Serial    string `toml:"serial"` // bind.SerialDate or bind.SerialIncrement
	// InsecureDefaults leaves zone transfers, recursion and BIND's CHAOS answers as
	// BIND has them where named.conf says nothing, instead of closing them.
	InsecureDefaults bool `toml:"insecure_defaults"`
	// StatisticsPort is where named serves statistics to bindholed, once they
	// are turned on.
	StatisticsPort uint16 `toml:"statistics_port"`
}

func defaults() Config {
	return Config{
		Listen:   "0.0.0.0:8080",
		TLSPort:  8443,
		StateDir: "/var/lib/bindhole",
		Auth: Auth{
			TokenFile:      "/etc/bindhole/token",
			SessionTimeout: 30 * time.Minute,
		},
		Bind: Bind{
			Rndc:      "/usr/sbin/rndc",
			Checkzone: "/usr/bin/named-checkzone",
			Checkconf: "/usr/bin/named-checkconf",
			Dig:       "/usr/bin/dig",
			Service:   "named",
			NamedConf: "/etc/bind/named.conf",
			ZoneConf:  "/etc/bind/named.conf.bindhole",
			ZoneDir:   "/etc/bind/zones",
			Serial:    bind.SerialDate,
			// SELinux lets named listen in the range for temporary ports, but
			// not on the usual 8053.
			StatisticsPort: 58053,
		},
	}
}

// Load requires the file: the defaults could open the API to a network that the
// lost file kept out.
func Load(path string) (Config, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Config{}, err
	}
	// It names programs that bindholed runs as root.
	if !safefile.OnlyRootChanges(info) {
		return Config{}, fmt.Errorf("%s: others than root can change this file: run chown root and chmod 600 on it", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	cfg, err := parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func parse(data []byte) (Config, error) {
	cfg := defaults()
	meta, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return Config{}, err
	}
	// The decoder skips unknown keys, and a misspelled "listen" would then
	// leave the API open on every interface.
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return Config{}, fmt.Errorf("unknown key %q", unknown[0])
	}
	// The decoder ignores case, so one file could set the same key twice.
	for _, key := range meta.Keys() {
		if name := key.String(); name != strings.ToLower(name) {
			return Config{}, fmt.Errorf("unknown key %q, keys are lower case", name)
		}
	}
	return cfg, cfg.validate()
}

// Get returns a setting as text to scripts, by a key like "bind.zone_dir".
func (c Config) Get(key string) (string, error) {
	value, ok := c.settings()[key]
	if !ok {
		return "", fmt.Errorf("there is no setting %q", key)
	}
	return value, nil
}

func (c Config) settings() map[string]string {
	all := map[string]string{}
	var add func(prefix string, table reflect.Value)
	add = func(prefix string, table reflect.Value) {
		for field, value := range table.Fields() {
			key := prefix + field.Tag.Get("toml")
			switch v := value.Interface().(type) {
			case Auth, Bind:
				add(key+".", value)
			default:
				all[key] = fmt.Sprint(v)
			}
		}
	}
	add("", reflect.ValueOf(c))
	return all
}

var unitName = regexp.MustCompile(`^[A-Za-z0-9_.@:][A-Za-z0-9_.@:-]*$`)

// TLSAddress is where the web UI is with TLS: the host of listen, at tls_port.
func (c Config) TLSAddress() string {
	host, _, _ := net.SplitHostPort(c.Listen) // validate has checked listen
	return net.JoinHostPort(host, strconv.Itoa(int(c.TLSPort)))
}

func (c Config) validateWeb() error {
	_, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return fmt.Errorf("listen: %q is not a port number", port)
	}
	if c.TLSPort == 0 {
		return errors.New("tls_port: 0 is not a port number")
	}
	if c.TLS && port == strconv.Itoa(int(c.TLSPort)) {
		return errors.New("tls_port: must differ from the port of listen, which redirects to it")
	}
	if c.HSTS && !(c.TLS && c.TLSPort == 443) {
		return errors.New("hsts: needs tls = true and tls_port = 443, as browsers then use no other port")
	}
	return nil
}

// Proxies returns TrustedProxies as networks.
func (c Config) Proxies() ([]netip.Prefix, error) {
	var networks []netip.Prefix
	for _, text := range c.TrustedProxies {
		network, err := netip.ParsePrefix(text)
		if err != nil {
			addr, addrErr := netip.ParseAddr(text)
			if addrErr != nil {
				return nil, fmt.Errorf("trusted_proxies: %q is not an address or network", text)
			}
			network = netip.PrefixFrom(addr, addr.BitLen())
		}
		networks = append(networks, network)
	}
	return networks, nil
}

func (c Config) validate() error {
	if err := c.validateWeb(); err != nil {
		return err
	}
	// The lower limit also catches a bare number, which means nanoseconds.
	if t := c.Auth.SessionTimeout; t < time.Minute || t > auth.MaxSessionAge {
		return errors.New(`auth.session_timeout: must be between "1m" and "24h", with the unit`)
	}
	for _, host := range c.AllowedHosts {
		if host == "" || strings.ContainsAny(host, ":/ ") {
			return fmt.Errorf("allowed_hosts: %q is not a host name, leave out http:// and the port", host)
		}
	}
	if _, err := c.Proxies(); err != nil {
		return err
	}
	if c.KeepVersions < 0 {
		return errors.New("keep_versions: must be 0, which keeps all, or more")
	}
	if s := c.Bind.Serial; s != bind.SerialDate && s != bind.SerialIncrement {
		return fmt.Errorf("bind.serial: must be %q or %q", bind.SerialDate, bind.SerialIncrement)
	}
	if c.Bind.StatisticsPort == 0 {
		return errors.New("bind.statistics_port: 0 is not a port number")
	}
	if !unitName.MatchString(c.Bind.Service) {
		return fmt.Errorf("bind.service: %q is not the name of a systemd unit", c.Bind.Service)
	}
	paths := [][2]string{
		{"state_dir", c.StateDir},
		{"auth.token_file", c.Auth.TokenFile},
		{"bind.rndc", c.Bind.Rndc},
		{"bind.checkzone", c.Bind.Checkzone},
		{"bind.checkconf", c.Bind.Checkconf},
		{"bind.dig", c.Bind.Dig},
		{"bind.named_conf", c.Bind.NamedConf},
		{"bind.zone_conf", c.Bind.ZoneConf},
		{"bind.zone_dir", c.Bind.ZoneDir},
	}
	if c.Bind.RndcKey != "" {
		paths = append(paths, [2]string{"bind.rndc_key", c.Bind.RndcKey})
	}
	for _, p := range paths {
		key, path := p[0], p[1]
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%s: %q is not an absolute path", key, path)
		}
		// Some of the paths go into named.conf, where these are special.
		if strings.ContainsAny(path, `"\*?[`) || strings.ContainsFunc(path, unicode.IsControl) {
			return fmt.Errorf("%s: %q has a character that does not work in named.conf", key, path)
		}
	}
	return nil
}
