package migrations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var migrationFilename = regexp.MustCompile(`^([0-9]{6})_([a-z0-9][a-z0-9_]*)\.sql$`)

const (
	migrationLockID       = int64(0x4f4d4e4947524558)
	migrationCleanupLimit = 5 * time.Second
	schemaMigrationsDDL   = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version BIGINT PRIMARY KEY CHECK (version > 0),
    name TEXT NOT NULL CHECK (name <> ''),
    checksum BYTEA NOT NULL CHECK (octet_length(checksum) = 32),
    applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
)`
)

type migration struct {
	version  int64
	name     string
	sql      string
	checksum [sha256.Size]byte
}

// ErrLegacyMigrationHistory classifies a database migrated by the legacy
// coordinator. Its schema is not upgraded: the cutover to this release is a
// fresh install.
var ErrLegacyMigrationHistory = errors.New("database holds the legacy coordinator migration history; this release has no migration path from legacy data, so the cutover is a fresh install on an empty database")

// legacyHistory names every migration the legacy coordinator shipped after its
// chain was squashed, by version. A recorded migration with one of these
// versions and names is legacy history whatever its checksum, including a
// build that never shipped, unless it is exactly the embedded migration of
// that version. Version 1 shares its name with the clean baseline, so a
// version-1 baseline that is not the embedded one is legacy only with the
// shipped legacy checksum; otherwise it is a changed clean baseline. Beside
// the legacy schema, any recorded history is legacy, including the pre-squash
// chain these names do not cover and an emptied history.
var legacyHistory = map[int64]string{
	1:  "baseline",
	2:  "subscription_prompt_evidence",
	3:  "participant_handoff_provenance",
	4:  "review_admission",
	5:  "work_item_collaboration",
	6:  "planning",
	7:  "ci_qualified_admission",
	8:  "human_input_presentation",
	9:  "github_label_write_obligations",
	10: "closure_cancelled_recovery",
	11: "live_result_protocol",
	12: "recovery_result_publication",
	13: "turn_requests_and_result_receipts",
}

// legacyBaselineChecksum is the SHA-256 of the shipped legacy baseline.
const legacyBaselineChecksum = "d60372f5dd419cb3516d1d4177e75dfffc9adad0b3a4ad898fdbfb2f892d3ba5"

// legacySchemaSQL detects the legacy coordinator's Workflow table, which the
// clean baseline never creates. Every legacy history, pre-squash or not,
// created it.
const legacySchemaSQL = `SELECT to_regclass('public.workflows') IS NOT NULL`

// recordedMigration is one row of the recorded migration history.
type recordedMigration struct {
	version  int64
	name     string
	checksum []byte
}

func legacyMigration(entry recordedMigration, expected []migration) bool {
	if name, ok := legacyHistory[entry.version]; !ok || name != entry.name {
		return false
	}
	for _, migration := range expected {
		if migration.version == entry.version && migration.name == entry.name && bytes.Equal(entry.checksum, migration.checksum[:]) {
			return false
		}
	}
	if entry.version == 1 {
		return hex.EncodeToString(entry.checksum) == legacyBaselineChecksum
	}
	return true
}

// Files contains the ordered SQL migrations bundled with the service.
//
//go:embed *.sql
var Files embed.FS

// Run applies every pending embedded migration in version order.
func Run(ctx context.Context, pool *pgxpool.Pool) error {
	return run(ctx, pool, Files)
}

func run(ctx context.Context, pool *pgxpool.Pool, files fs.FS) (runErr error) {
	if pool == nil {
		return errors.New("run migrations: nil PostgreSQL pool")
	}

	migrations, err := discover(files)
	if err != nil {
		return err
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLockID); err != nil {
		closeErr := closeMigrationConnection(conn)
		return errors.Join(fmt.Errorf("lock migrations: %w", err), closeErr)
	}
	defer func() {
		runErr = errors.Join(runErr, unlockMigrationConnection(conn))
	}()

	if _, err := conn.Exec(ctx, schemaMigrationsDDL); err != nil {
		return fmt.Errorf("create migration history: %w", err)
	}
	if err := checkHistory(ctx, conn, migrations, true); err != nil {
		return err
	}

	for _, migration := range migrations {
		if err := applyMigration(ctx, conn, migration); err != nil {
			return err
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *pgxpool.Conn, migration migration) (applyErr error) {
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin migration %06d_%s.sql: %w", migration.version, migration.name, err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), migrationCleanupLimit)
		defer cancel()
		if err := tx.Rollback(cleanupCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			applyErr = errors.Join(applyErr, fmt.Errorf("roll back migration %06d_%s.sql: %w", migration.version, migration.name, err))
		}
	}()

	if err := apply(ctx, tx, migration); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration %06d_%s.sql: %w", migration.version, migration.name, err)
	}
	return nil
}

func unlockMigrationConnection(conn *pgxpool.Conn) error {
	// Session locks survive transactions, so cleanup must outlive a canceled Run context.
	cleanupCtx, cancel := context.WithTimeout(context.Background(), migrationCleanupLimit)
	defer cancel()

	var unlocked bool
	if err := conn.QueryRow(cleanupCtx, `SELECT pg_advisory_unlock($1)`, migrationLockID).Scan(&unlocked); err != nil {
		return errors.Join(fmt.Errorf("unlock migrations: %w", err), closeMigrationConnection(conn))
	}
	conn.Release()
	if !unlocked {
		return errors.New("unlock migrations: advisory lock was not held")
	}
	return nil
}

func closeMigrationConnection(conn *pgxpool.Conn) error {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), migrationCleanupLimit)
	defer cancel()
	if err := conn.Hijack().Close(cleanupCtx); err != nil {
		return fmt.Errorf("close migration connection: %w", err)
	}
	return nil
}

// Check verifies that PostgreSQL contains exactly the bundled migration history without changing it.
func Check(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return errors.New("check migrations: nil PostgreSQL pool")
	}
	expected, err := discover(Files)
	if err != nil {
		return err
	}
	return checkHistory(ctx, pool, expected, false)
}

type historySource interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// checkHistory rejects legacy coordinator history before comparing the
// recorded history with the expected prefix, so that a legacy database is
// never reported as a checksum mismatch or changed.
func checkHistory(ctx context.Context, source historySource, expected []migration, allowPending bool) error {
	rows, err := source.Query(ctx, `SELECT version, name, checksum FROM schema_migrations ORDER BY version`)
	if err != nil {
		return fmt.Errorf("read migration history: %w", err)
	}
	var history []recordedMigration
	for rows.Next() {
		var entry recordedMigration
		if err := rows.Scan(&entry.version, &entry.name, &entry.checksum); err != nil {
			rows.Close()
			return fmt.Errorf("scan migration history: %w", err)
		}
		history = append(history, entry)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read migration history: %w", err)
	}
	legacySchema := false
	schemaRows, err := source.Query(ctx, legacySchemaSQL)
	if err != nil {
		return fmt.Errorf("inspect legacy schema: %w", err)
	}
	for schemaRows.Next() {
		if err := schemaRows.Scan(&legacySchema); err != nil {
			schemaRows.Close()
			return fmt.Errorf("inspect legacy schema: %w", err)
		}
	}
	schemaRows.Close()
	if err := schemaRows.Err(); err != nil {
		return fmt.Errorf("inspect legacy schema: %w", err)
	}
	return compareHistory(history, expected, legacySchema, allowPending)
}

// compareHistory classifies recorded history against the expected migrations.
// Any recorded history beside the legacy schema is legacy history, even an
// empty one.
func compareHistory(history []recordedMigration, expected []migration, legacySchema, allowPending bool) error {
	if legacySchema {
		if len(history) == 0 {
			return fmt.Errorf("%w (legacy schema with an empty recorded history)", ErrLegacyMigrationHistory)
		}
		return fmt.Errorf("%w (recorded %06d_%s.sql)", ErrLegacyMigrationHistory, history[0].version, history[0].name)
	}
	for _, entry := range history {
		if legacyMigration(entry, expected) {
			return fmt.Errorf("%w (recorded %06d_%s.sql)", ErrLegacyMigrationHistory, entry.version, entry.name)
		}
	}
	index := 0
	for _, entry := range history {
		version, name, checksum := entry.version, entry.name, entry.checksum
		if index >= len(expected) {
			return fmt.Errorf("database contains unknown migration %06d_%s.sql", version, name)
		}
		migration := expected[index]
		if version != migration.version || name != migration.name || !bytes.Equal(checksum, migration.checksum[:]) {
			return fmt.Errorf("migration %06d_%s.sql differs from recorded history; incompatible release baseline", migration.version, migration.name)
		}
		index++
	}
	if !allowPending && index != len(expected) {
		migration := expected[index]
		return fmt.Errorf("database is missing migration %06d_%s.sql", migration.version, migration.name)
	}
	return nil
}

func discover(files fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}

	migrations := make([]migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".sql" {
			continue
		}

		matches := migrationFilename.FindStringSubmatch(entry.Name())
		if matches == nil {
			return nil, fmt.Errorf("invalid migration filename %q", entry.Name())
		}
		version, err := strconv.ParseInt(matches[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse migration version %q: %w", entry.Name(), err)
		}
		if version == 0 {
			return nil, fmt.Errorf("migration version must be positive in %q", entry.Name())
		}
		contents, err := fs.ReadFile(files, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", entry.Name(), err)
		}
		migrations = append(migrations, migration{
			version:  version,
			name:     matches[2],
			sql:      string(contents),
			checksum: sha256.Sum256(contents),
		})
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].version < migrations[j].version
	})
	for i := 1; i < len(migrations); i++ {
		if migrations[i-1].version == migrations[i].version {
			return nil, fmt.Errorf("duplicate migration version %06d", migrations[i].version)
		}
	}
	return migrations, nil
}

func apply(ctx context.Context, tx pgx.Tx, migration migration) error {
	var recordedName string
	var recordedChecksum []byte
	err := tx.QueryRow(ctx, `
SELECT name, checksum
FROM schema_migrations
WHERE version = $1`, migration.version).Scan(&recordedName, &recordedChecksum)
	if err == nil {
		if recordedName != migration.name || !bytes.Equal(recordedChecksum, migration.checksum[:]) {
			return fmt.Errorf("migration %06d_%s.sql differs from recorded history", migration.version, migration.name)
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read migration %06d history: %w", migration.version, err)
	}

	if _, err := tx.Exec(ctx, migration.sql); err != nil {
		return fmt.Errorf("apply migration %06d_%s.sql: %w", migration.version, migration.name, err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO schema_migrations (version, name, checksum)
VALUES ($1, $2, $3)`, migration.version, migration.name, migration.checksum[:]); err != nil {
		return fmt.Errorf("record migration %06d_%s.sql: %w", migration.version, migration.name, err)
	}
	return nil
}
