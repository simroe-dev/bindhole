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

// runFront serves the web UI, and passes the requests of the API on to the worker at socket.
// It gets none of the secrets that logins are checked against.
func runFront(ctx context.Context, socket string) error {
	client := worker.NewClient(socket)
	settings, err := client.Settings(ctx)
	if err != nil {
		return fmt.Errorf("get the settings from the worker: %w", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", webui.Handler())
	mux.Handle("/api/", api.Forward(client.Transport()))
	servers, err := openWeb(settings, client.Certificate, mux)
	if err != nil {
		return err
	}
	ui := servers[0].listener.Addr()
	slog.Info("bindholed started", "version", version, "listen", ui, "tls", settings.TLSListen != "")
	return serve(ctx, servers)
}
