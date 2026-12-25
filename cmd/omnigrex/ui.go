package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/server"
	"github.com/jozala/omnigrex/internal/ui"
)

// uiIdentity is who makes a request to the UI, as settings say (UI-Q19).
func uiIdentity(settings config.Config) ui.Identity {
	return ui.Identity{
		UserHeader: settings.UIUserHeader, NameHeader: settings.UINameHeader, EmailHeader: settings.UIEmailHeader,
		SingleUser: settings.UISingleUser,
	}
}

// uiHandler is the UI and its API over core, as settings say.
func uiHandler(settings config.Config, core *coordinator.Coordinator, logger *slog.Logger) http.Handler {
	return ui.NewHandler(ui.Config{
		Coordinator: core, Identity: uiIdentity(settings), URL: settings.UIURL, Application: ui.EmbeddedApplication(), Logger: logger,
	})
}

// serveUI serves handler, the UI and its API, on a listener of its own at
// settings.UIAddr, and serves nothing without an address (UI-Q20).
func serveUI(ctx context.Context, settings config.Config, logger *slog.Logger, handler http.Handler) error {
	if settings.UIAddr == "" {
		<-ctx.Done()
		return nil
	}
	return server.RunHandlerForPeople(ctx, settings.UIAddr, settings.ShutdownTimeout, logger, "ui", handler)
}
