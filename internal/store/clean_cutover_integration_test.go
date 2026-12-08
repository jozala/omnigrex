//go:build integration

package store_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/migrations"
)

// Phase-two plan sections 1, 3.10, 3.13, 6.4 (F1b), and 6.5: after F1b the
// legacy coordinator is gone and production intake hands normalized events to
// a coordinator stub that accepts them and produces no effects until V1
// replaces it; a database with legacy migration history is refused at
// startup with the fresh-install cutover error.
//
// Assumed API, written before it exists:
//
//	// WebhookInbox is the PostgreSQL binding of webhook intake: the
//	// Handler's durable insert boundary and the Processor's inbox.
//	func (*store.Store) WebhookInbox() store.WebhookInbox
//	type WebhookInbox interface {
//		webhook.DeliveryInbox
//		webhook.Inbox
//	}
//	// InertCoordinator is the production webhook.Coordinator between F1b
//	// and V1, composed by cmd/omnigrex: it durably completes every claimed
//	// delivery through the inbox and produces no other effect. ApplyPending
//	// never applies anything.
//	func webhook.NewInertCoordinator(webhook.Inbox) *webhook.InertCoordinator
//
// and migrations.ErrLegacyMigrationHistory (see the migrations package).

// unbound-issue-labeled-no-effects: through the real webhook Handler, the
// PostgreSQL inbox, the real Processor, and the production stub coordinator,
// labeling an Issue that no Workflow is bound to, with any label (including
// omnigrex:run), closing it, and reopening it produce no GitHub mutation and
// no Turn admission. Every delivery is persisted once and completed. The
// only durable state that intake may create is the delivery itself and its
// normalized event; every other table stays exactly as the clean baseline
// left it, so no Turn request, Agent Turn, Session, job, or GitHub effect
// obligation is recorded for later workers to act on.
func TestUnboundIssueLabeledProducesNoEffects(t *testing.T) {
	database, pool := openCleanStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	inbox := database.WebhookInbox()
	secret := []byte("unbound-issue-webhook-secret")
	handler, err := webhook.NewHandler(secret, inbox, func(err error) { t.Errorf("webhook Handler error: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	var coordinator webhook.Coordinator = webhook.NewInertCoordinator(inbox)
	processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator: coordinator, ClaimOwner: "unbound-issue", LeaseDuration: 30 * time.Second,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
		OnError: func(err error) { t.Errorf("webhook Processor error: %v", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	before := tableRowCounts(t, ctx, pool)

	type delivery struct{ id, action, label string }
	deliveries := []delivery{
		{uuid.NewString(), "labeled", "omnigrex:run"},
		{uuid.NewString(), "labeled", "omnigrex:plan"},
		{uuid.NewString(), "labeled", "omnigrex:workflow:x"},
		{uuid.NewString(), "labeled", "bug"},
		{uuid.NewString(), "closed", ""},
		{uuid.NewString(), "reopened", ""},
	}
	for _, sent := range append(slices.Clone(deliveries), deliveries[0]) {
		payload := map[string]any{
			"action":       sent.action,
			"installation": map[string]any{"id": 77},
			"sender":       map[string]any{"id": 42, "login": "Maintainer"},
			"repository":   map[string]any{"id": 9123, "name": "repo", "owner": map[string]any{"login": "owner"}},
			"issue":        map[string]any{"id": 98123, "number": 123, "state": "open", "title": "Unbound Issue"},
		}
		if sent.label != "" {
			payload["label"] = map[string]any{"name": sent.label}
		}
		if status := postSignedWebhook(t, handler, secret, sent.id, "issues", payload); status != http.StatusAccepted {
			t.Fatalf("Handler(%s %s) status = %d, want 202", sent.action, sent.label, status)
		}
	}
	for processed := 0; ; processed++ {
		if processed > 4*len(deliveries) {
			t.Fatal("webhook Processor did not become quiescent")
		}
		done, err := processor.ProcessNext(ctx)
		if err != nil {
			t.Fatalf("ProcessNext() error = %v", err)
		}
		if !done {
			break
		}
	}

	for _, sent := range deliveries {
		var status string
		var lastError *string
		var processedAt *time.Time
		if err := pool.QueryRow(ctx, `SELECT status, last_error, processed_at FROM webhook_deliveries WHERE delivery_id = $1`, sent.id).Scan(&status, &lastError, &processedAt); err != nil {
			t.Fatalf("delivery %s %s was not persisted: %v", sent.action, sent.label, err)
		}
		if (status != "PROCESSED" && status != "IGNORED") || lastError != nil || processedAt == nil {
			t.Errorf("delivery %s %s = status %s, error %v, processed %v; want completed without failure", sent.action, sent.label, status, lastError, processedAt)
		}
	}
	after := tableRowCounts(t, ctx, pool)
	if after["webhook_deliveries"]-before["webhook_deliveries"] != int64(len(deliveries)) {
		t.Errorf("webhook_deliveries grew by %d, want each of the %d deliveries persisted once", after["webhook_deliveries"]-before["webhook_deliveries"], len(deliveries))
	}
	for table, count := range after {
		if table == "webhook_deliveries" || table == "normalized_events" {
			continue
		}
		if count != before[table] {
			t.Errorf("table %s changed from %d to %d rows: the stub coordinator produced an effect", table, before[table], count)
		}
	}
	if processed, err := coordinator.ApplyPending(ctx); processed || err != nil {
		t.Fatalf("ApplyPending() = (%t, %v), want nothing pending and nothing applied", processed, err)
	}
}

// The service refuses to start against a database whose migration history
// comes from the legacy coordinator; it neither migrates nor reinterprets it.
func TestOpenRefusesLegacyMigrationHistory(t *testing.T) {
	postgres := startPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, postgres.databaseURL(true))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	applyLegacyMigrationHistory(t, ctx, pool)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	database, err := store.Open(ctx, postgres.databaseURL(false), passwordFile, store.Config{})
	if err == nil {
		database.Close()
		t.Fatal("store.Open(legacy database) succeeded, want the fresh-install refusal")
	}
	if !errors.Is(err, migrations.ErrLegacyMigrationHistory) || !strings.Contains(strings.ToLower(err.Error()), "fresh install") {
		t.Fatalf("store.Open(legacy database) error = %v, want migrations.ErrLegacyMigrationHistory naming the fresh-install cutover", err)
	}
	var recorded int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&recorded); err != nil || recorded != 13 {
		t.Fatalf("legacy history = %d rows, %v; want it untouched", recorded, err)
	}
}

// applyLegacyMigrationHistory produces a database exactly as the legacy
// migrator left it: every legacy migration applied in order and recorded
// with its version, name, and SHA-256 checksum.
func applyLegacyMigrationHistory(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	legacy := os.DirFS(filepath.Join("migrations", "testdata", "legacy"))
	names, err := fs.Glob(legacy, "*.sql")
	if err != nil || len(names) != 13 {
		t.Fatalf("legacy migrations = %v, %v; want 13", names, err)
	}
	slices.Sort(names)
	if _, err := pool.Exec(ctx, `
CREATE TABLE schema_migrations (
    version BIGINT PRIMARY KEY CHECK (version > 0),
    name TEXT NOT NULL CHECK (name <> ''),
    checksum BYTEA NOT NULL CHECK (octet_length(checksum) = 32),
    applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
)`); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		contents, err := fs.ReadFile(legacy, name)
		if err != nil {
			t.Fatal(err)
		}
		var version int64
		var migration string
		if _, err := fmt.Sscanf(name, "%06d_", &version); err != nil {
			t.Fatal(err)
		}
		migration = strings.TrimSuffix(name[len("000000_"):], ".sql")
		checksum := sha256.Sum256(contents)
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(contents)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`, version, migration, checksum[:])
			return err
		}); err != nil {
			t.Fatalf("apply legacy migration %s: %v", name, err)
		}
	}
}

// tableRowCounts counts the rows of every table in the public schema.
func tableRowCounts(t *testing.T, ctx context.Context, pool *pgxpool.Pool) map[string]int64 {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		var count int64
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&count); err != nil {
			t.Fatal(err)
		}
		counts[table] = count
	}
	return counts
}

func postSignedWebhook(t *testing.T, handler http.Handler, secret []byte, deliveryID, event string, payload any) int {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	request := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-GitHub-Delivery", deliveryID)
	request.Header.Set("X-GitHub-Event", event)
	request.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response.Code
}
