//go:build integration

package store_test

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/runtime/agent"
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
//
// ResultDelivery.Acknowledge is the only consumption mechanism for every
// route, the legacy route included; the binding may record a neutral
// consumption receipt beside the legacy settlement or corroboration records
// committed in the same transaction.

func TestPostgresTurnRequestConformance(t *testing.T) {
	runTurnRequestConformance(t, newPostgresPlatformHarness)
}

func TestPostgresCancellationConformance(t *testing.T) {
	runCancellationConformance(t, newPostgresPlatformHarness)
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

// TestPostgresLegacyRouteResultsAreDeliveredThroughResultDeliveries requires
// one delivery path: a live result published by the legacy composition on
// the legacy route is claimed through the same ResultDeliveries port as every
// other route, with one owner at a time. How the legacy consumer commits its
// settlement through Acknowledge is left to the implementation.
func TestPostgresLegacyRouteResultsAreDeliveredThroughResultDeliveries(t *testing.T) {
	databases, _ := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	triggerPreparationWorkflow(t, database, ctx, "7c100000-0000-4000-8000-000000000001", "7c100000-0000-4000-8000-000000000002")
	prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "legacy-route-profile", "openai/legacy-route")
	turn := prepared.Turn

	var prompts atomic.Int32
	worker := newPhaseNineExecutionWorker(t, database, &phaseNineExecutionLauncher{store: database},
		countingLivePrompter(&prompts, agent.Outcome{Admitted: true, Status: agent.Completed}, nil))
	if processed, err := worker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("execution ProcessNext() = (%t, %v)", processed, err)
	}
	published, err := database.GetAgentTurnResult(ctx, turn.ID, turn.ExecutionEpoch)
	if err != nil {
		t.Fatalf("GetAgentTurnResult() error = %v", err)
	}

	legacyRoute := turnexecution.ResultRoute(store.LegacyAgentTurnResultRoute)
	delivery, claimed, err := databases[1].ResultDeliveries().ClaimResult(ctx, legacyRoute, "legacy-consumer", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimResult(%s) = (%t, %v), want the legacy live result", legacyRoute, claimed, err)
	}
	result := delivery.Result()
	if result.AgentTurnID != turn.ID || result.ExecutionEpoch != turn.ExecutionEpoch || result.Route != legacyRoute || result.Digest == "" ||
		result.Technical.PromptResponse == nil || result.Technical.PromptResponse.Status != agent.Completed ||
		result.Technical.Capture.SHA256 != published.Technical.Capture.SHA256 {
		t.Fatalf("legacy delivery = %#v, want the published legacy result %#v", result, published)
	}
	if duplicate, again, err := database.ResultDeliveries().ClaimResult(ctx, legacyRoute, "legacy-consumer-2", time.Minute); err != nil || again {
		t.Fatalf("second ClaimResult(%s) = (%#v, %t, %v), want the leased delivery excluded", legacyRoute, duplicate, again, err)
	}
	if prompts.Load() != 1 {
		t.Fatalf("prompts = %d, want exactly one", prompts.Load())
	}
}
