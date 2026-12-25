package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/courier"
	"bindhole/engine/internal/helper"
	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/share"
	"bindhole/engine/internal/socket"
	"bindhole/engine/internal/statedir"
	"bindhole/engine/internal/statschannel"
	"bindhole/engine/internal/tlscert"
	"bindhole/engine/internal/worker"
)

// runWorker checks the logins, and changes BIND as the requests ask it to that the web process
// passes on.
func runWorker(ctx context.Context, configPath string, at sockets) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	used, err := findPrograms(cfg)
	if err != nil {
		return err
	}
	toHelper := helper.NewClient(at.helper)
	conf := used.namedConf(cfg)
	conf.Etc = toHelper
	conf.Checkconf.Missing = "If the file is there, run the installer again: the worker sees only what named.conf named when the installer last ran."
	options, err := apiOptions(cfg, used, conf, toHelper)
	if err != nil {
		return err
	}
	certificate, err := loadCertificate(cfg, configPath)
	if err != nil {
		return err
	}
	queue := courier.NewQueue()
	shared, err := newShare(cfg, used, options, certificate, queue)
	if err != nil {
		return err
	}
	options.Share, options.Cluster = shared, shared
	answers := newWorker(certificate, api.New(options))
	listener, err := socket.ListenFor(at.worker, at.webUser)
	if err != nil {
		return err
	}
	servers := []webServer{newServer(answers.Handler(), listener)}
	servers = append(servers, openSocket(at.reader, at.readerGroup, api.NewReader(options))...)
	servers = append(servers, openSyncSocket(at, queue)...)
	warnReadOnly(cfg.StateDir, cfg.Bind.ZoneDir)
	applyDefaults(ctx, conf, used.rndc) // before the API can change named.conf
	if err := options.Zones.NoteLockedRecords(ctx); err != nil {
		slog.Warn("cannot note the records of locks", "error", err)
	}
	defer startSampler(ctx, options.Traffic, conf)()
	defer startSharing(ctx, shared)()
	slog.Info("bindholed worker started", "version", version)
	return serve(ctx, servers)
}

// warnReadOnly finds directories of bindhole.conf that the sandbox of the unit does not know.
func warnReadOnly(dirs ...string) {
	for _, dir := range dirs {
		if errors.Is(unix.Access(dir, unix.W_OK), unix.EROFS) {
			slog.Warn("bindholed-worker.service may not write here: run the installer again",
				"directory", dir)
		}
	}
}

// loadConfig also warns about what the admin should change.
func loadConfig(path string) (config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, err
	}
	if !cfg.Auth.PasswordHash.IsSet() {
		slog.Warn("no web password is set, so only the API token works")
		return cfg, nil
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
		slog.Warn("other users can read the password hash in the config file: run chmod 600 on it",
			"file", path)
	}
	return cfg, nil
}

func apiOptions(
	cfg config.Config, used programs, conf *namedconf.Conf, toHelper *helper.Client,
) (api.Options, error) {
	token, err := auth.LoadToken(cfg.Auth.TokenFile)
	if err != nil {
		return api.Options{}, err
	}
	journalReader, err := used.account.JournalReader()
	if err != nil {
		return api.Options{}, err
	}
	proxies, err := cfg.Proxies()
	if err != nil {
		return api.Options{}, err
	}
	journal := querylog.Journal{
		Path:    "/usr/bin/journalctl",
		Unit:    cfg.Bind.Service,
		Account: journalReader,
	}
	zones := used.zones(cfg, conf)
	zones.Journal = &journal // for the guardrails
	return api.Options{
		Version:        version,
		Named:          named{used.rndc, toHelper},
		Conf:           conf,
		Zones:          zones,
		Journal:        journal,
		Traffic:        &statschannel.Traffic{},
		Pending:        statedir.NewPending(filepath.Join(cfg.StateDir, "pending.json")),
		StatisticsPort: cfg.Bind.StatisticsPort,
		Dig:            program.Dig{Path: cfg.Bind.Dig, Account: used.account},
		Token:          token,
		RemoteToken:    cfg.Auth.RemoteToken,
		Password:       cfg.Auth.PasswordHash,
		ViewerPassword: cfg.Auth.ViewerHash,
		SavePassword:   toHelper.SavePassword,
		SessionTimeout: cfg.Auth.SessionTimeout,
		Hosts:          serverNames(cfg),
		Proxies:        proxies,
	}, nil
}

// newShare returns the part of this server in a cluster, which needs TLS.
func newShare(
	cfg config.Config,
	used programs,
	options api.Options,
	certificate *tlscert.Loader,
	queue *courier.Queue,
) (*share.Share, error) {
	name, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	var der func() ([]byte, error)
	if certificate != nil {
		der = func() ([]byte, error) {
			cert, err := certificate.Certificate(nil)
			if err != nil {
				return nil, err
			}
			return cert.Certificate[0], nil
		}
	}
	return share.New(share.Config{
		Dir:     filepath.Join(cfg.StateDir, "cluster"),
		Zones:   options.Zones,
		Conf:    options.Conf,
		Pending: options.Pending,
		Named:   used.rndc,
		Dig:     options.Dig,
		Courier: queue,
		Cert:    der,
		Name:    name,
		Port:    cfg.TLSPort,
	})
}

// openSyncSocket returns a server for the sync process, or none, as on a system without its
// user. Then a cluster cannot send anything.
func openSyncSocket(at sockets, queue *courier.Queue) []webServer {
	listener, err := socket.ListenFor(at.sync, at.syncUser)
	if err != nil {
		slog.Warn("there is no socket for bindholed-sync, so a cluster cannot sync", "error", err)
		return nil
	}
	return []webServer{newServer(queue.Handler(), listener)}
}

// startSharing keeps the cluster in sync until the returned function is called.
func startSharing(ctx context.Context, shared *share.Share) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	running.Go(func() { shared.Run(ctx) })
	return func() {
		cancel()
		running.Wait()
	}
}

// loadCertificate returns the loader of the TLS certificate, which notices a renewal, or nil
// without TLS.
func loadCertificate(cfg config.Config, configPath string) (*tlscert.Loader, error) {
	if !cfg.TLS {
		return nil, nil
	}
	certificate, err := tlscert.Load(certFiles(configPath))
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%w (if it is a link to a folder that the worker cannot see, run the installer again)", err)
	}
	return certificate, err
}

// newWorker returns what the web process gets from the worker.
func newWorker(certificate *tlscert.Loader, handler http.Handler) *worker.Server {
	s := &worker.Server{API: api.Forwarded(handler)}
	if certificate != nil {
		s.Certificate = func() (*tls.Certificate, error) { return certificate.Certificate(nil) }
	}
	return s
}
