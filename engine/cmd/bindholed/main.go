// Command bindholed manages the local BIND server via a REST API and web UI. It runs as four
// processes. The web process has the ports, as a user without rights. The worker checks the
// logins and changes BIND. The helper does for it what needs all rights of root. The sync
// process sends what the worker has for the other servers of a cluster.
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

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/statedir"
	"bindhole/engine/internal/statschannel"
)

// version is a var, as the build sets it with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	chosen, err := parseFlags(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		os.Exit(2) // parseFlags has printed why
	}
	if chosen.flag == "worker" && chosen.daemon {
		if err := confine(); err != nil {
			slog.Error("bindholed failed", "error", err)
			os.Exit(1)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = chosen.run(ctx)
	stop()
	if err == nil {
		return
	}
	if chosen.daemon {
		slog.Error("bindholed failed", "error", err)
	} else {
		fmt.Fprintln(os.Stderr, "bindholed:", err)
	}
	os.Exit(1)
}

// serve tells systemd that the servers listen, and runs them until ctx is done or one fails.
func serve(ctx context.Context, servers []webServer) error {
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
func applyDefaults(ctx context.Context, conf *namedconf.Conf, rndc program.Rndc) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	changes, skipped, err := conf.ApplyDefaults(ctx)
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

// restarter does what rndc cannot.
type restarter interface{ Restart(context.Context) error }

// named is all that the API needs to control BIND.
type named struct {
	program.Rndc
	restarter
}

// startSampler keeps the history of the statistics until the returned function
// is called.
func startSampler(
	ctx context.Context, traffic *statschannel.Traffic, conf *namedconf.Conf,
) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var sampling sync.WaitGroup
	sampling.Go(func() { traffic.Run(ctx, readStatistics(conf)) })
	return func() {
		cancel()
		sampling.Wait()
	}
}

// readStatistics gives the sampler the counts, while statistics are on.
func readStatistics(conf *namedconf.Conf) func(context.Context) (statschannel.Snapshot, error) {
	return func(ctx context.Context) (statschannel.Snapshot, error) {
		port, _, err := conf.StatisticsChannel()
		if err != nil || port == 0 {
			return statschannel.Snapshot{}, cmp.Or(err, errors.New("statistics are off"))
		}
		return statschannel.Read(ctx, port)
	}
}

// programs are what bindholed runs as the user of named.
type programs struct {
	account *program.Account
	rndc    program.Rndc
}

func findPrograms(cfg config.Config) (programs, error) {
	account, err := program.FindAccount(cfg.Bind.User)
	if err != nil {
		return programs{}, err
	}
	rndc := program.Rndc{Path: cfg.Bind.Rndc, Key: cfg.Bind.RndcKey, Account: account}
	return programs{account: account, rndc: rndc}, nil
}

func (p programs) namedConf(cfg config.Config) *namedconf.Conf {
	return &namedconf.Conf{
		Path:      cfg.Bind.NamedConf,
		ZoneConf:  cfg.Bind.ZoneConf,
		StateDir:  statedir.Dir{Path: cfg.StateDir, Keep: cfg.KeepVersions},
		Checkconf: program.Checkconf{Path: cfg.Bind.Checkconf, Account: p.account},
		Account:   p.account,
		Insecure:  cfg.Bind.InsecureDefaults,
	}
}

func (p programs) zones(cfg config.Config, conf *namedconf.Conf) *bind.Zones {
	return &bind.Zones{
		Dir:       cfg.Bind.ZoneDir,
		StateDir:  conf.StateDir,
		Checkzone: program.Checkzone{Path: cfg.Bind.Checkzone, Account: p.account},
		Conf:      conf,
		Serial:    cfg.Bind.Serial,
		Cache:     &bind.Cache{},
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
func listen(address string) (*net.TCPListener, error) {
	network := "tcp"
	if addr, err := netip.ParseAddrPort(address); err == nil && addr.Addr().Is4() {
		network = "tcp4"
	}
	resolved, err := net.ResolveTCPAddr(network, address)
	if err != nil {
		return nil, err
	}
	return net.ListenTCP(network, resolved)
}
