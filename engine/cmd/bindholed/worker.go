package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/tlscert"
	"bindhole/engine/internal/worker"
)

// sockets are where the worker answers, and whom.
type sockets struct {
	front, frontUser    string // the process of the web UI
	reader, readerGroup string // the users who may run bindhole status without sudo
}

// runWorker checks the logins, and changes BIND as the requests ask it to that the process of
// the web UI passes on.
func runWorker(ctx context.Context, configPath string, at sockets) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	traffic := &bind.Traffic{}
	options, err := apiOptions(cfg, configPath, traffic)
	if err != nil {
		return err
	}
	answers, err := newWorker(cfg, configPath, api.New(options))
	if err != nil {
		return err
	}
	listener, err := listenFront(at.front, at.frontUser)
	if err != nil {
		return err
	}
	servers := []webServer{newServer(answers.Handler(), listener)}
	servers = append(servers, openSocket(at.reader, at.readerGroup, api.NewReader(options))...)
	applyDefaults(ctx, cfg) // before the API can change named.conf
	defer startSampler(ctx, traffic, namedConf(cfg))()
	slog.Info("bindholed worker started", "version", version)
	return serve(ctx, servers)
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

func apiOptions(cfg config.Config, configPath string, traffic *bind.Traffic) (api.Options, error) {
	token, err := auth.LoadToken(cfg.Auth.TokenFile)
	if err != nil {
		return api.Options{}, err
	}
	conf := namedConf(cfg)
	return api.Options{
		Version: version,
		Named: named{
			bind.Rndc{Path: cfg.Bind.Rndc, Key: cfg.Bind.RndcKey},
			bind.Service{Systemctl: "/usr/bin/systemctl", Unit: cfg.Bind.Service},
		},
		Conf:           conf,
		Zones:          newZones(cfg, conf),
		Journal:        bind.Journal{Path: "/usr/bin/journalctl", Unit: cfg.Bind.Service},
		Traffic:        traffic,
		StatisticsPort: cfg.Bind.StatisticsPort,
		Dig:            bind.Dig{Path: cfg.Bind.Dig},
		Token:          token,
		RemoteToken:    cfg.Auth.RemoteToken,
		Password:       cfg.Auth.PasswordHash,
		SavePassword:   func(hash auth.Hash) error { return config.SavePasswordHash(configPath, hash) },
		SessionTimeout: cfg.Auth.SessionTimeout,
		Hosts:          serverNames(cfg),
	}, nil
}

// newWorker returns what the web UI's process gets from the worker.
func newWorker(cfg config.Config, configPath string, handler http.Handler) (*worker.Server, error) {
	s := &worker.Server{Settings: worker.Settings{Listen: cfg.Listen}, API: api.Forwarded(handler)}
	if !cfg.TLS {
		return s, nil
	}
	cert, err := certificate(cfg, certFiles(configPath))
	if err != nil {
		return nil, fmt.Errorf("TLS certificate: %w", err)
	}
	s.Settings.TLSListen, s.Certificate = cfg.TLSAddress(), cert
	return s, nil
}

// certificate makes a self-signed certificate if there is none, and reads it again once it
// has been renewed.
func certificate(cfg config.Config, files tlscert.Files) (func() (*tls.Certificate, error), error) {
	created, err := files.Create(certNames(cfg))
	if err != nil {
		return nil, err
	}
	if created {
		slog.Info("created a self-signed TLS certificate", "file", files.Cert)
	}
	loader, err := tlscert.Load(files)
	if err != nil {
		return nil, err
	}
	return func() (*tls.Certificate, error) { return loader.Certificate(nil) }, nil
}
