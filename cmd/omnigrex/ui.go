package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/server"
)

// serveUI serves handler, the UI and its API, on a listener of its own at
// settings.UIAddr, and serves nothing without an address (UI-Q20).
func serveUI(ctx context.Context, settings config.Config, logger *slog.Logger, handler http.Handler) error {
	if settings.UIAddr == "" {
		<-ctx.Done()
		return nil
	}
	return server.RunHandler(ctx, settings.UIAddr, settings.ShutdownTimeout, logger, "ui", handler)
}
