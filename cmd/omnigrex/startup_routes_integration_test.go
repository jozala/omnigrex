//go:build integration

package main

// Phase-two V1 PostgreSQL part, brief item 3: the composition registers the
// configurable coordinator's result route, so startup accepts a database
// whose admitted Turns the coordinator consumes, and still refuses, before
// any worker starts, a database holding work on any route it cannot handle.
// Pending work is never remapped.
//
// Expected API, written before it exists:
//
//	package coordinator // internal/coordinator
//
//	// ResultRoute is the result route of the configurable coordinator's
//	// Turns: the route its Turn requests are admitted on, which the
//	// composition registers with the Store and validates at startup.
//	const ResultRoute turnexecution.ResultRoute
//
// The test seeds one admitted Turn on a route and runs the composition root
// against the database. The configuration is valid up to the result-route
// validation and invalid right after it (no GitHub App key files), so run
// returns before any service starts: with the route validation error when
// the route is not registered, and with a later startup error otherwise.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/postgrestest"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

var sharedPostgres postgrestest.Shared

// TestMain removes the shared PostgreSQL server after the integration tests.
func TestMain(m *testing.M) {
	code := m.Run()
	if err := sharedPostgres.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "remove the shared PostgreSQL server: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func TestStartupAcceptsTheCoordinatorRouteAndRefusesAnUnknownOne(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")
	for name, tc := range map[string]struct {
		route   turnexecution.ResultRoute
		refused bool
	}{
		"the configurable coordinator's route": {route: coordinator.ResultRoute},
		"a route no consumer is composed for":  {route: "UNCOMPOSED_ROUTE", refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			settings := startupSettings(t)
			seedAdmittedTurn(t, settings, tc.route)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			err := run(ctx, settings, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err == nil {
				t.Fatal("run() = nil, want a startup error from the incomplete GitHub configuration")
			}
			if refused := errors.Is(err, store.ErrAgentTurnResultRouteUnregistered); refused != tc.refused {
				t.Fatalf("run() error = %v; refused for an unregistered route = %t, want %t", err, refused, tc.refused)
			}
			if tc.refused && !strings.Contains(err.Error(), string(tc.route)) {
				t.Errorf("run() error = %v, want it to name the unregistered route %s", err, tc.route)
			}
		})
	}
}

// startupSettings is a configuration on a new, empty database whose GitHub
// App key files do not exist.
func startupSettings(t *testing.T) config.Config {
	t.Helper()
	withPassword, err := url.Parse(sharedPostgres.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	password, _ := withPassword.User.Password()
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(password), 0o600); err != nil {
		t.Fatal(err)
	}
	withPassword.User = url.User(withPassword.User.Username())
	missing := filepath.Join(t.TempDir(), "missing")
	environment := map[string]string{
		"OMNIGREX_DATABASE_URL":                      withPassword.String(),
		"OMNIGREX_DATABASE_PASSWORD_SECRET_FILE":     passwordFile,
		"OMNIGREX_GITHUB_DEVELOPER_APP_ID":           "101",
		"OMNIGREX_GITHUB_REVIEWER_APP_ID":            "102",
		"OMNIGREX_GITHUB_DEVELOPER_PRIVATE_KEY_FILE": filepath.Join(missing, "developer.pem"),
		"OMNIGREX_GITHUB_REVIEWER_PRIVATE_KEY_FILE":  filepath.Join(missing, "reviewer.pem"),
		"OMNIGREX_GITHUB_WEBHOOK_SECRET_FILE":        filepath.Join(missing, "webhook-secret"),
		"OMNIGREX_PROVIDER_CREDENTIALS_FILE":         filepath.Join(missing, "provider.json"),
		"OMNIGREX_PI_IMAGE":                          "registry.example/omnigrex/pi@sha256:" + strings.Repeat("a", 64),
		"OMNIGREX_PI_PLATFORM":                       "linux/arm64",
	}
	settings, err := config.Load(func(name string) string { return environment[name] }, func(name string) (string, bool) {
		value, found := environment[name]
		return value, found
	})
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	settings.ReadinessTimeout, settings.ShutdownTimeout = 30*time.Second, 10*time.Second
	return settings
}

// seedAdmittedTurn admits one Turn on route into a seeded Agent Session of
// the configured database, through a Store that registers route.
func seedAdmittedTurn(t *testing.T, settings config.Config, route turnexecution.ResultRoute) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	database, err := store.Open(ctx, settings.DatabaseURL, settings.DatabasePasswordSecretFile, store.Config{
		ResultRoutes: []store.AgentTurnResultRoute{store.AgentTurnResultRoute(route)},
	})
	if err != nil {
		t.Fatalf("open the seeding Store: %v", err)
	}
	defer database.Close()
	password, err := os.ReadFile(settings.DatabasePasswordSecretFile)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := url.Parse(settings.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	connection.User = url.UserPassword(connection.User.Username(), string(password))
	pool, err := pgxpool.New(ctx, connection.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	participant, session := uuid.NewString(), uuid.NewString()
	statePath := "assignment-" + participant + "/runtime-state"
	digest := strings.Repeat("a", 64)
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, owner_kind, owner_id, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, 'fixture', 'startup-routes', 'pi-rpc', 'v2', $2, 'sha256:test', $3)`, participant, digest, statePath); err != nil {
		t.Fatalf("seed Agent Participant: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_session_id, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status, runtime_capabilities
)
VALUES ($1, $2, 1, $6, 'pi-rpc', 'v2', $3, 'sha256:test', $4, 'ACTIVE', $5)`, session, participant, digest, statePath,
		json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`), session); err != nil {
		t.Fatalf("seed Agent Session: %v", err)
	}
	if _, err := database.TurnRequests().Submit(ctx, turnexecution.TurnRequest{
		ID: uuid.NewString(), SessionID: session, Intent: json.RawMessage(`{"fixture":true}`), Route: route,
	}); err != nil {
		t.Fatalf("admit a Turn on %s: %v", route, err)
	}
}
