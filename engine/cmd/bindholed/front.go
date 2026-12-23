package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/webui"
	"bindhole/engine/internal/worker"
)

// runFront serves the web UI and the logins, and passes everything else to the worker at
// socket.
func runFront(ctx context.Context, socket string) error {
	client := worker.NewClient(socket)
	settings, err := client.Settings(ctx)
	if err != nil {
		return fmt.Errorf("get the settings from the worker: %w", err)
	}
	cfg := settings.Config
	servers, err := openWeb(cfg, client.Certificate, newHandler(settings, client))
	if err != nil {
		return err
	}
	ui := servers[0].listener.Addr()
	slog.Info("bindholed started", "version", version, "listen", ui, "tls", cfg.TLS)
	return serve(ctx, servers)
}

// newHandler returns what the web ports serve.
func newHandler(settings worker.Settings, client *worker.Client) http.Handler {
	cfg := settings.Config
	mux := http.NewServeMux()
	mux.Handle("/", webui.Handler())
	mux.Handle("/api/", api.New(api.Options{
		Token:          settings.Token,
		RemoteToken:    cfg.Auth.RemoteToken,
		Password:       cfg.Auth.PasswordHash,
		SavePassword:   client.SavePassword,
		SessionTimeout: cfg.Auth.SessionTimeout,
		Hosts:          settings.Hosts,
		Worker:         api.Forward(client.Transport()),
	}))
	return mux
}
