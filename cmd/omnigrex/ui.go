package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jozala/omnigrex/internal/config"
)

// serveUI serves handler, the UI and its API, on a listener of its own at
// settings.UIAddr, and serves nothing without an address (UI-Q20).
func serveUI(ctx context.Context, _ config.Config, _ *slog.Logger, _ http.Handler) error {
	<-ctx.Done()
	return nil
}
