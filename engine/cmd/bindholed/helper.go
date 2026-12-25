package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/helper"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/socket"
)

// runHelper makes the token and the certificate that bindholed needs, gives the web process
// its ports, and does what the worker orders.
func runHelper(ctx context.Context, configPath string, at sockets) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if _, err := auth.LoadToken(cfg.Auth.TokenFile); err != nil { // which makes a missing one
		return err
	}
	if err := createCertificate(cfg, configPath); err != nil {
		return err
	}
	ports, err := socket.ListenFor(at.ports, at.webUser)
	if err != nil {
		return err
	}
	orders, err := socket.Listen(at.helper, "")
	if err != nil {
		return errors.Join(err, ports.Close())
	}
	server := &helper.Server{
		Restart: program.Service{Systemctl: "/usr/bin/systemctl", Unit: cfg.Bind.Service}.Restart,
		SavePassword: func(role auth.Role, hash auth.Hash) error {
			return config.SavePasswordHash(configPath, role, hash)
		},
		Files: filesInEtc(cfg),
	}
	giving := make(chan error, 1)
	go func() {
		giving <- helper.ServePorts(ports, func() (helper.Web, []*net.TCPListener, error) {
			return openPorts(cfg)
		})
	}()
	slog.Info("bindholed helper started", "version", version)
	err = serve(ctx, []webServer{newServer(server.Handler(), orders)})
	return errors.Join(err, ports.Close(), <-giving)
}

// createCertificate makes a self-signed certificate if there is none.
func createCertificate(cfg config.Config, configPath string) error {
	if !cfg.TLS {
		return nil
	}
	files := certFiles(configPath)
	created, err := files.Create(certNames(cfg))
	if err != nil {
		return fmt.Errorf("TLS certificate: %w", err)
	}
	if created {
		slog.Info("created a self-signed TLS certificate", "file", files.Cert)
	}
	return nil
}

// filesInEtc are those that the worker cannot replace, as it may not write to all of /etc.
func filesInEtc(cfg config.Config) (paths []string) {
	for _, path := range []string{cfg.Bind.NamedConf, cfg.Bind.ZoneConf} {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
		if filepath.Dir(path) == "/etc" {
			paths = append(paths, path)
		}
	}
	return paths
}

// openPorts opens the port of the web UI, and with TLS then the one that redirects to it.
func openPorts(cfg config.Config) (helper.Web, []*net.TCPListener, error) {
	var listeners []*net.TCPListener
	for _, address := range webAddresses(cfg) {
		l, err := listen(address)
		if err != nil {
			return helper.Web{}, listeners, err
		}
		listeners = append(listeners, l)
	}
	if !cfg.TLS {
		return helper.Web{}, listeners, nil
	}
	_, port, err := net.SplitHostPort(cfg.TLSAddress())
	return helper.Web{TLSPort: port, HSTS: cfg.HSTS}, listeners, err
}
