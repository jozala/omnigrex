//go:build integration

package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The PostgreSQL bindings of the platform ports run the same conformance
// suites as the memory bindings. The production platform persistence stays
// Workflow-keyed in phase one (plan section 7.6), so the fixture provisions a
// real legacy owner (Workflow, Attempt, Participant, and Session) for each
// Agent Session, outside the core contract, and binds submission to that
// owner's legacy application record.
//
// Assumed PostgreSQL API, beyond the existing bindings:
//
//	store.Config.ResultRoutes []store.AgentTurnResultRoute   // routes registered by composition
//	func (*store.Store) TurnRequests(owner store.AgentTurnSpec) turnexecution.TurnRequests
//	func (*store.Store) ResultDeliveries() turnexecution.ResultDeliveries
//
// TurnRequests binds neutral submission to the legacy application record of
// one owner (its Attempt, Stage, Purpose, and Agent Profile provenance); a
// request whose Session is not that owner's Session is ErrTurnRequestInvalid.
// Executions are claimed through the existing production claim
// (ClaimAndAcquireAgentTurn) and bound with AgentTurnExecution.

func TestPostgresTurnRequestConformance(t *testing.T) {
	runTurnRequestConformance(t, newPostgresPlatformHarness)
}

func TestPostgresTurnExecutionConformance(t *testing.T) {
	runTurnExecutionConformance(t, newPostgresPlatformHarness)
}

func TestPostgresResultDeliveryConformance(t *testing.T) {
	runResultDeliveryConformance(t, newPostgresPlatformHarness)
}

type postgresPlatformHarness struct {
	database *store.Store
	pool     *pgxpool.Pool
	next     int
}

func newPostgresPlatformHarness(t *testing.T) platformHarness {
	t.Helper()
	postgres := startPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword), 0o600); err != nil {
		t.Fatalf("write database password: %v", err)
	}
	config := builtinStoreConfig(t)
	config.ResultRoutes = []store.AgentTurnResultRoute{
		store.LegacyAgentTurnResultRoute,
		store.AgentTurnResultRoute(conformanceRoute), store.AgentTurnResultRoute(conformanceOtherRoute),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	database, err := openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, config)
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(database.Close)
	return &postgresPlatformHarness{database: database, pool: openPool(t, postgres.databaseURL(true))}
}

func (harness *postgresPlatformHarness) NewSession(t *testing.T) platformSession {
	t.Helper()
	harness.next++
	fixture := seedAgentSession(t, harness.pool, harness.next)
	ctx := context.Background()
	// The legacy owner admits implementation Turns, as legacy preparation
	// leaves it; this is owner provisioning outside the core contract.
	if _, err := harness.pool.Exec(ctx, `
UPDATE workflows
SET status = $2, state_revision = GREATEST(state_revision, 1),
    desired_assignment_status = 'ACTIVE', desired_runtime_state = 'ACTIVE'
WHERE id = $1`, fixture.workflowID, string(workflow.StateDeveloping)); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = $2 WHERE id = $1`, fixture.attemptID, workflow.StageImplementation); err != nil {
		t.Fatal(err)
	}
	return platformSession{ID: fixture.sessionID, Requests: harness.database.TurnRequests(fixture.turnSpec())}
}

func (harness *postgresPlatformHarness) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) (turnexecution.Turn, bool, error) {
	lease, acquired, err := harness.database.ClaimAndAcquireAgentTurn(ctx, owner, leaseDuration, limit)
	if err != nil || !acquired {
		return nil, false, err
	}
	turn, err := harness.database.AgentTurnExecution(lease)
	return turn, err == nil, err
}

func (harness *postgresPlatformHarness) Deliveries() turnexecution.ResultDeliveries {
	return harness.database.ResultDeliveries()
}
