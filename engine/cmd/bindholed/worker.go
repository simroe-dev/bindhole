package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/helper"
	"bindhole/engine/internal/share"
	"bindhole/engine/internal/socket"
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
	options, err := apiOptions(cfg, used, conf, toHelper)
	if err != nil {
		return err
	}
	answers, err := newWorker(cfg, configPath, api.New(options))
	if err != nil {
		return err
	}
	listener, err := socket.ListenFor(at.worker, at.webUser)
	if err != nil {
		return err
	}
	servers := []webServer{newServer(answers.Handler(), listener)}
	servers = append(servers, openSocket(at.reader, at.readerGroup, api.NewReader(options))...)
	warnReadOnly(cfg.StateDir, cfg.Bind.ZoneDir)
	applyDefaults(ctx, conf, used.rndc) // before the API can change named.conf
	defer startSampler(ctx, options.Traffic, conf)()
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
	cfg config.Config, used programs, conf *bind.NamedConf, toHelper *helper.Client,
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
	journal := bind.Journal{
		Path:    "/usr/bin/journalctl",
		Unit:    cfg.Bind.Service,
		Account: journalReader,
	}
	zones := used.zones(cfg, conf)
	zones.Journal = &journal // for the guardrails
	options := api.Options{
		Version:        version,
		Named:          named{used.rndc, toHelper},
		Conf:           conf,
		Zones:          zones,
		Journal:        journal,
		Traffic:        &bind.Traffic{},
		Pending:        bind.NewPending(filepath.Join(cfg.StateDir, "pending.json")),
		StatisticsPort: cfg.Bind.StatisticsPort,
		Dig:            bind.Dig{Path: cfg.Bind.Dig, Account: used.account},
		Token:          token,
		RemoteToken:    cfg.Auth.RemoteToken,
		Password:       cfg.Auth.PasswordHash,
		ViewerPassword: cfg.Auth.ViewerHash,
		SavePassword:   toHelper.SavePassword,
		SessionTimeout: cfg.Auth.SessionTimeout,
		Hosts:          serverNames(cfg),
		Proxies:        proxies,
	}
	// A server of a cluster publishes what it changes.
	shared, ok, err := share.Open(filepath.Join(cfg.StateDir, "cluster"), zones, conf)
	if err != nil {
		return api.Options{}, err
	}
	if ok {
		options.Share = shared
	}
	return options, nil
}

// newWorker returns what the web process gets from the worker.
func newWorker(cfg config.Config, configPath string, handler http.Handler) (*worker.Server, error) {
	s := &worker.Server{API: api.Forwarded(handler)}
	if !cfg.TLS {
		return s, nil
	}
	loader, err := tlscert.Load(certFiles(configPath)) // which notices a renewal
	if err != nil {
		return nil, err
	}
	s.Certificate = func() (*tls.Certificate, error) { return loader.Certificate(nil) }
	return s, nil
}
