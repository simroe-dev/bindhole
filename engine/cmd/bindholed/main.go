// Command bindholed manages the local BIND server via a REST API and web UI.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/webui"
)

// version is a var, as the build sets it with -ldflags "-X main.version=...".
var version = "dev"

// Exemption: over 60 lines because the flags and what they do are one flat list.
func main() {
	var job job
	configPath := flag.String("config", config.DefaultPath, "path of the config `file`")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Func("get", "print the setting with this `key`, like bind.zone_dir, and exit", func(key string) error {
		job = getSetting(key)
		return nil
	})
	flag.Func("add-include", "add the include line for the zones of bindhole to this `file`,\nwhich is named.conf or a part of it, and exit", func(path string) error {
		job = addInclude(path)
		return nil
	})
	remove := flag.Bool("remove-include", false, "remove that line if bindhole has no more zones, and exit")
	check := flag.Bool("check-delete", false, "fail if bindhole cannot delete all zones, and exit")
	reopen := flag.Bool("remove-defaults", false, "remove what bindholed closed in named.conf, and exit")
	var web webOptions
	flag.BoolVar(&web.tls, "enable-tls", false, "set tls = true in the config file, and exit")
	flag.BoolVar(&web.systemPorts, "system-ports", false,
		"move the web UI to port 80, and 443 with TLS, in the config file, and exit")
	pin := flag.Bool("tls-pin", false, "print the pin of the TLS certificate for curl, and exit")
	asked := flag.String("ask", "", "print what bindholed answers on its socket for `path`, and exit")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "bindholed: unexpected argument %q\n", flag.Arg(0))
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Not a job, as it needs no config file, which only root can read.
	if *asked != "" {
		if err := ask(ctx, socketPath, *asked, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "bindholed:", err)
			os.Exit(1)
		}
		return
	}
	switch {
	case *remove:
		job = removeInclude
	case *check:
		job = checkDelete
	case *reopen:
		job = removeDefaults
	case *pin:
		job = printPin(*configPath)
	case web != (webOptions{}):
		job = setUpWeb(*configPath, web)
	}
	if job != nil {
		if err := job.do(ctx, *configPath, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "bindholed:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(ctx, *configPath); err != nil {
		slog.Error("bindholed failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if cfg.Auth.PasswordHash.IsSet() {
		if info, err := os.Stat(configPath); err == nil && info.Mode().Perm()&0o077 != 0 {
			slog.Warn("other users can read the password hash in the config file: run chmod 600 on it", "file", configPath)
		}
	} else {
		slog.Warn("no web password is set, so only the API token works")
	}
	traffic := &bind.Traffic{}
	handler, reader, err := newHandler(cfg, configPath, traffic)
	if err != nil {
		return err
	}
	servers, err := openWeb(cfg, configPath, handler)
	if err != nil {
		return err
	}
	servers = append(servers, openSocket(socketPath, socketGroup, reader)...)
	applyDefaults(ctx, cfg) // before the API can change named.conf
	if err := notifyReady(); err != nil {
		for _, s := range servers {
			s.listener.Close()
		}
		return fmt.Errorf("cannot tell systemd about the start: %w", err)
	}
	failed := make(chan error, len(servers))
	for _, s := range servers {
		go func() { failed <- s.serve() }()
	}
	defer startSampler(ctx, traffic, namedConf(cfg))()
	ui := servers[0].listener.Addr()
	slog.Info("bindholed started", "version", version, "listen", ui, "tls", cfg.TLS)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	slog.Info("bindholed stops")
	return stopWeb(ctx, servers)
}

// applyDefaults has BIND closed, or opened again, as bindhole.conf says. A
// failure does not stop bindholed, as its UI helps to correct named.conf.
func applyDefaults(ctx context.Context, cfg config.Config) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	changes, skipped, err := namedConf(cfg).ApplyDefaults(ctx)
	if len(skipped) > 0 {
		slog.Warn("cannot edit these options of named, check them by hand", "options", skipped)
	}
	if err != nil {
		slog.Warn("cannot close the options of named", "error", err)
	}
	if changes == nil {
		return
	}
	slog.Info("options of named changed", "options", strings.Join(changes, "; "))
	rndc := bind.Rndc{Path: cfg.Bind.Rndc, Key: cfg.Bind.RndcKey}
	if err := rndc.Reconfig(ctx); err != nil {
		slog.Warn("named does not use the new options yet", "error", err)
	}
}

// Running changes get this long at a stop, so TimeoutStopSec in
// bindholed.service has to be longer.
const stopTimeout = time.Minute

func shutDown(ctx context.Context, server *http.Server, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		return fmt.Errorf("stop while a request is still running: %w", err)
	}
	return nil
}

// named combines rndc with systemd, as rndc cannot restart the server.
type named struct {
	bind.Rndc
	bind.Service
}

// startSampler keeps the history of the statistics until the returned function
// is called.
func startSampler(ctx context.Context, traffic *bind.Traffic, conf *bind.NamedConf) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var sampling sync.WaitGroup
	sampling.Go(func() { traffic.Run(ctx, readStatistics(conf)) })
	return func() {
		cancel()
		sampling.Wait()
	}
}

// readStatistics gives the sampler the counts, while statistics are on.
func readStatistics(conf *bind.NamedConf) func(context.Context) (bind.Statistics, error) {
	return func(ctx context.Context) (bind.Statistics, error) {
		port, _, err := conf.StatisticsChannel()
		if err != nil || port == 0 {
			return bind.Statistics{}, cmp.Or(err, errors.New("statistics are off"))
		}
		return bind.ReadStatistics(ctx, port)
	}
}

// newHandler returns what the web ports serve, and what the socket serves.
func newHandler(
	cfg config.Config, configPath string, traffic *bind.Traffic,
) (web, reader http.Handler, err error) {
	token, err := auth.LoadToken(cfg.Auth.TokenFile)
	if err != nil {
		return nil, nil, err
	}
	conf := namedConf(cfg)
	options := api.Options{
		Version: version,
		Named: named{
			bind.Rndc{Path: cfg.Bind.Rndc, Key: cfg.Bind.RndcKey},
			bind.Service{Systemctl: "/usr/bin/systemctl", Unit: cfg.Bind.Service},
		},
		Conf:     conf,
		Zones:    newZones(cfg, conf),
		Journal:  bind.Journal{Path: "/usr/bin/journalctl", Unit: cfg.Bind.Service},
		Traffic:  traffic,
		Token:    token,
		Password: cfg.Auth.PasswordHash,
		SavePassword: func(hash auth.Hash) error {
			return config.SavePasswordHash(configPath, hash)
		},
		SessionTimeout: cfg.Auth.SessionTimeout,
		Hosts:          serverNames(cfg),
		StatisticsPort: cfg.Bind.StatisticsPort,
		RemoteToken:    cfg.Auth.RemoteToken,
		Dig:            bind.Dig{Path: cfg.Bind.Dig},
	}
	mux := http.NewServeMux()
	mux.Handle("/", webui.Handler())
	mux.Handle("/api/", api.New(options))
	return mux, api.NewReader(options), nil
}

func namedConf(cfg config.Config) *bind.NamedConf {
	return &bind.NamedConf{
		Path:      cfg.Bind.NamedConf,
		ZoneConf:  cfg.Bind.ZoneConf,
		StateDir:  bind.StateDir{Dir: cfg.StateDir, Keep: cfg.KeepVersions},
		Checkconf: bind.Checkconf{Path: cfg.Bind.Checkconf},
		Insecure:  cfg.Bind.InsecureDefaults,
	}
}

func newZones(cfg config.Config, conf *bind.NamedConf) *bind.Zones {
	return &bind.Zones{
		Dir:       cfg.Bind.ZoneDir,
		StateDir:  conf.StateDir,
		Checkzone: bind.Checkzone{Path: cfg.Bind.Checkzone},
		Conf:      conf,
		Serial:    cfg.Bind.Serial,
	}
}

// notifyReady tells systemd that the port is ours. Before that any local user
// could listen on it, so the bindhole command sends the token only once the
// unit is active.
func notifyReady() error {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return nil
	}
	conn, err := net.Dial("unixgram", path)
	if err != nil {
		return err
	}
	_, err = conn.Write([]byte("READY=1"))
	return errors.Join(err, conn.Close())
}

// listen keeps 0.0.0.0 to IPv4: with "tcp" it would take IPv6 too, past a
// firewall that only covers IPv4.
func listen(address string) (net.Listener, error) {
	network := "tcp"
	if addr, err := netip.ParseAddrPort(address); err == nil && addr.Addr().Is4() {
		network = "tcp4"
	}
	return net.Listen(network, address)
}
