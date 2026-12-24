package main

import (
	"context"
	"log/slog"

	"bindhole/engine/internal/courier"
)

// runSync sends what the worker has for the other servers of a cluster, as a user without
// rights, and hands the answers back. It needs no config file, which only root can read.
func runSync(ctx context.Context, _ string, at sockets) error {
	if err := notifyReady(); err != nil {
		return err
	}
	slog.Info("bindholed sync started", "version", version)
	return courier.Run(ctx, at.sync)
}
