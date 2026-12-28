//go:build integration

package store_test

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/migrations"
	"github.com/jozala/omnigrex/internal/store/postgrestest"
)

const (
	postgresUser     = postgrestest.User
	postgresPassword = postgrestest.Password
	postgresDatabase = postgrestest.Database
)

// builtinStoreConfig registers the platform conformance result routes, as
// composition registers its coordinators' routes.
func builtinStoreConfig(t *testing.T) store.Config {
	t.Helper()
	return store.Config{ResultRoutes: []store.AgentTurnResultRoute{
		store.AgentTurnResultRoute(conformanceRoute), store.AgentTurnResultRoute(conformanceOtherRoute),
	}}
}

func TestRunExecutesMigrationsExactlyOnceUnderConcurrentCalls(t *testing.T) {
	t.Parallel()
	postgres := startIsolatedPostgres(t)
	pool := openPool(t, postgres.databaseURL(true))
	const callers = 8
	start := make(chan struct{})
	errors := make(chan error, callers)
	var wait sync.WaitGroup
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			errors <- migrations.Run(ctx, pool)
		}()
	}
	close(start)
	wait.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if want := bundledMigrationCount(t); count != want {
		t.Fatalf("migration count = %d, want %d", count, want)
	}
	contents, err := migrations.Files.ReadFile("000001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(contents)
	var checksum []byte
	if err := pool.QueryRow(ctx, `SELECT checksum FROM schema_migrations WHERE version = 1`).Scan(&checksum); err != nil {
		t.Fatal(err)
	}
	if string(checksum) != string(want[:]) {
		t.Fatalf("migration checksum = %x, want %x", checksum, want)
	}
	for _, table := range []string{"agent_participants", "agent_sessions", "agent_turn_requests", "agent_turn_result_receipts", "agent_turn_results", "agent_turn_slots", "agent_turns", "execution_backend_binding", "execution_reservations", "job_attempts", "jobs", "participant_retention_generations", "participant_retention_targets", "pi_runtime_profile_compatibility_results", "retained_runtime_states", "runtime_profile_contracts", "tool_invocations", "webhook_deliveries", "work_item_collaboration", "workspace_captures"} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('public.' || $1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Errorf("table %q is missing", table)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE schema_migrations SET checksum = decode(repeat('00', 32), 'hex')`); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Run(ctx, pool); err == nil || !strings.Contains(err.Error(), migrations.ErrLegacyMigrationHistory.Error()) {
		t.Fatalf("changed history accepted: %v", err)
	}
}

func TestOpenUsesPasswordSecretAndReturnsReadyStore(t *testing.T) {
	t.Parallel()
	postgres := startIsolatedPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	database, err := openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, builtinStoreConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	pool := openPool(t, postgres.databaseURL(true))
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if want := bundledMigrationCount(t); count != want {
		t.Fatalf("migration count = %d, want %d", count, want)
	}
	database.Close()
	if err := database.Ready(ctx); err == nil {
		t.Fatal("closed database reported ready")
	}
}

func bundledMigrationCount(t *testing.T) int {
	t.Helper()
	files, err := migrations.Files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

func TestOpenReadOnlyDoesNotApplyMigrations(t *testing.T) {
	t.Parallel()
	postgres := startPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	database, err := store.OpenReadOnly(ctx, postgres.databaseURL(false), passwordFile)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.CheckMigrations(ctx); err == nil {
		t.Fatal("empty database reported migrated")
	}
	pool := openPool(t, postgres.databaseURL(true))
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("read-only open created migration history")
	}
}

func TestOpenReadOnlyChecksCurrentMigrationHistory(t *testing.T) {
	t.Parallel()
	postgres := startPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	writable, err := openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, builtinStoreConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	writable.Close()
	database, err := store.OpenReadOnly(ctx, postgres.databaseURL(false), passwordFile)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.CheckMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	pool := openPool(t, postgres.databaseURL(true))
	if _, err := pool.Exec(ctx, `UPDATE schema_migrations SET name = 'changed' WHERE version = 1`); err != nil {
		t.Fatal(err)
	}
	if err := database.CheckMigrations(ctx); err == nil {
		t.Fatal("changed migration history accepted")
	}
}

func openPool(t *testing.T, databaseURL string) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	return pool
}
