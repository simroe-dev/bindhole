// Command bindholed is the bindhole daemon. It serves the REST API and the web
// UI, and controls the local BIND server.
package main

import (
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
	"syscall"
	"time"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/webui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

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
	if *remove {
		job = removeInclude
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

// run serves until ctx ends.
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
	handler, err := newHandler(cfg, configPath)
	if err != nil {
		return err
	}
	listener, err := listen(cfg.Listen)
	if err != nil {
		return err
	}
	if err := notifyReady(); err != nil {
		listener.Close()
		return fmt.Errorf("cannot tell systemd about the start: %w", err)
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      3 * time.Minute, // a new zone needs up to 20 seconds for the lock, and 120 for four checks
		IdleTimeout:       2 * time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	slog.Info("bindholed started", "version", version, "listen", listener.Addr())

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	slog.Info("bindholed stops")
	return shutDown(ctx, server, stopTimeout)
}

// A stop waits this long for changes that are running. systemd kills bindholed
// after 90 seconds.
const stopTimeout = time.Minute

// shutDown stops the server. It waits for the requests that are running, but not
// longer than timeout.
func shutDown(ctx context.Context, server *http.Server, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		return fmt.Errorf("stop while a request is still running: %w", err)
	}
	return nil
}

// named is the BIND server: most commands go through rndc, and a restart through
// systemd.
type named struct {
	bind.Rndc
	bind.Service
}

// newHandler puts the API and the web UI together.
func newHandler(cfg config.Config, configPath string) (http.Handler, error) {
	token, err := auth.LoadToken(cfg.Auth.TokenFile)
	if err != nil {
		return nil, err
	}
	conf := namedConf(cfg)
	mux := http.NewServeMux()
	mux.Handle("/", webui.Handler())
	mux.Handle("/api/", api.New(api.Options{
		Version: version,
		Named: named{
			bind.Rndc{Path: cfg.Bind.Rndc, Key: cfg.Bind.RndcKey},
			bind.Service{Systemctl: "/usr/bin/systemctl", Unit: cfg.Bind.Service},
		},
		Conf: conf,
		Zones: &bind.Zones{
			Dir:       cfg.Bind.ZoneDir,
			StateDir:  conf.StateDir,
			Checkzone: bind.Checkzone{Path: cfg.Bind.Checkzone},
			Conf:      conf,
			Serial:    cfg.Bind.Serial,
		},
		Token:    token,
		Password: cfg.Auth.PasswordHash,
		SavePassword: func(hash auth.Hash) error {
			return config.SavePasswordHash(configPath, hash)
		},
		SessionTimeout: cfg.Auth.SessionTimeout,
	}))
	return mux, nil
}

func namedConf(cfg config.Config) *bind.NamedConf {
	return &bind.NamedConf{
		Path:      cfg.Bind.NamedConf,
		ZoneConf:  cfg.Bind.ZoneConf,
		StateDir:  bind.StateDir{Dir: cfg.StateDir, Keep: cfg.KeepVersions},
		Checkconf: bind.Checkconf{Path: cfg.Bind.Checkconf},
	}
}

// notifyReady tells systemd that the daemon has its port, if systemd has started it.
// Until then the port is free for every user of the machine, so the bindhole command
// sends the API token only if systemd says that the daemon is active.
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

// listen opens the port. For 0.0.0.0, net.Listen with "tcp" would also accept
// IPv6 connections. Someone with a firewall for IPv4 only would not expect that.
func listen(address string) (net.Listener, error) {
	network := "tcp"
	if addr, err := netip.ParseAddrPort(address); err == nil && addr.Addr().Is4() {
		network = "tcp4"
	}
	return net.Listen(network, address)
}
