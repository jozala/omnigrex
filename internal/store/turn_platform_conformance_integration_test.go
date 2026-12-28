//go:build integration

package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Phase-two plan sections 3.13, 6.4 (F1b), 8, and 11 (Q21): the phase-one
// platform conformance suites keep running on PostgreSQL, now on the clean
// schema with an owner that is not a Workflow. The fixture provisions an
// Agent Session for an opaque owner of kind "test"; no Workflow, Attempt,
// Stage, Purpose, Role, or Agent Profile exists anywhere.
//
// Assumed PostgreSQL API, written before it exists:
//
//	// Owner is the opaque coordinator owner of platform records.
//	type Owner struct{ Kind, ID string }
//	// AgentSessionProvision is owner provisioning outside the port
//	// contract: a Participant of the owner, its Agent Session, and the
//	// Participant's immutable Runtime Profile binding.
//	type AgentSessionProvision struct {
//		Owner         Owner
//		ParticipantID string
//		SessionID     string
//		Runtime       runtimeprofile.Binding
//	}
//	func (*Store) ProvisionAgentSession(context.Context, AgentSessionProvision) error
//	// TurnRequests is the neutral submission port; the Session's
//	// provisioned owner owns every Turn admitted into it. A request for a
//	// Session that was never provisioned is ErrTurnRequestInvalid.
//	func (*Store) TurnRequests() turnexecution.TurnRequests
//	// TurnSource is the production execution claim, binding each claimed
//	// execution to the coordinator's trusted hooks.
//	func (*Store) TurnSource(TurnApplications) turnexecution.TurnSource
//	type TurnApplications interface {
//		Bind(TurnExecution) (turnexecution.TurnApplication, error)
//	}
//	// TurnExecution is one claimed execution as its coordinator sees it,
//	// the PostgreSQL counterpart of memory.Execution.
//	type TurnExecution struct {
//		Owner   Owner
//		Request turnexecution.TurnRequest
//		Key     execution.Key
//		Runtime runtimeprofile.Binding
//		Ledger  mcp.Ledger                                    // registration-bound mutation ledger
//		Session func(context.Context) (session.Record, error) // fenced read of the durable Session
//	}
//	func (*Store) ResultDeliveries() turnexecution.ResultDeliveries
//
// store.Open needs no legacy reducer or Workflow Definition: a Config with
// only ResultRoutes opens the clean schema.

func TestPostgresTurnRequestConformance(t *testing.T) {
	t.Parallel()
	runTurnRequestConformance(t, newPostgresPlatformHarness)
}

func TestPostgresCancellationConformance(t *testing.T) {
	t.Parallel()
	runCancellationConformance(t, newPostgresPlatformHarness)
}

func TestPostgresTurnExecutionConformance(t *testing.T) {
	t.Parallel()
	runTurnExecutionConformance(t, newPostgresPlatformHarness)
}

func TestPostgresPublishedHeadConformance(t *testing.T) {
	t.Parallel()
	runPublishedHeadConformance(t, func(t *testing.T) publishingHarness { return newPostgresPlatformHarness(t).(*postgresPlatformHarness) })
}

func TestPostgresResultDeliveryConformance(t *testing.T) {
	t.Parallel()
	runResultDeliveryConformance(t, newPostgresPlatformHarness)
}

// The owner binding is enforced, not assumed: a Session must be provisioned
// for an owner before it admits a Turn, an owner needs both its kind and its
// identity, and one Session belongs to exactly one owner.
func TestPostgresPlatformOwnerProvisioning(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	unprovisioned := platformSession{ID: uuid.NewString(), Requests: database.TurnRequests()}
	if acceptance, err := unprovisioned.Requests.Submit(ctx, platformRequest(unprovisioned, "unprovisioned", "task")); !errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
		t.Fatalf("Submit(unprovisioned Session) = (%#v, %v), want ErrTurnRequestInvalid", acceptance, err)
	}
	for name, owner := range map[string]store.Owner{
		"missing kind":     {ID: uuid.NewString()},
		"missing identity": {Kind: platformOwnerKind},
	} {
		if err := database.ProvisionAgentSession(ctx, store.AgentSessionProvision{
			Owner: owner, ParticipantID: uuid.NewString(), SessionID: uuid.NewString(), Runtime: platformRuntimeBinding(),
		}); err == nil {
			t.Errorf("ProvisionAgentSession(%s) accepted an incomplete owner", name)
		}
	}
	harness := &postgresPlatformHarness{database: database, pool: pool}
	session := harness.NewSession(t)
	if err := database.ProvisionAgentSession(ctx, store.AgentSessionProvision{
		Owner: store.Owner{Kind: platformOwnerKind, ID: uuid.NewString()}, ParticipantID: uuid.NewString(), SessionID: session.ID, Runtime: platformRuntimeBinding(),
	}); err == nil {
		t.Fatal("ProvisionAgentSession() provisioned one Session for two owners")
	}
	acceptance := submitPlatform(t, session, platformRequest(session, "owned", "task"))
	turn := claimPlatform(t, harness, "owner-worker", 4)
	if key := turn.Authority().Key; key.AgentTurnID != acceptance.AgentTurnID || key.AgentSessionID != session.ID {
		t.Fatalf("claimed %#v, want the Turn admitted into the test owner's Session", key)
	}
}

const platformOwnerKind = "test"

type postgresPlatformHarness struct {
	database *store.Store
	pool     *pgxpool.Pool
}

func newPostgresPlatformHarness(t *testing.T) platformHarness {
	t.Helper()
	database, pool := openCleanStore(t, conformanceRoute, conformanceOtherRoute)
	return &postgresPlatformHarness{database: database, pool: pool}
}

func (harness *postgresPlatformHarness) PassTime(t *testing.T, elapsed time.Duration) {
	t.Helper()
	passLeaseTime(t, harness.pool, t.Context(), elapsed)
}

func (harness *postgresPlatformHarness) NewSession(t *testing.T) platformSession {
	t.Helper()
	return harness.NewSessionOf(t, uuid.NewString())
}

func (harness *postgresPlatformHarness) NewSessionOf(t *testing.T, owner string) platformSession {
	t.Helper()
	sessionID := uuid.NewString()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := harness.database.ProvisionAgentSession(ctx, store.AgentSessionProvision{
		Owner:         store.Owner{Kind: platformOwnerKind, ID: owner},
		ParticipantID: uuid.NewString(), SessionID: sessionID, Runtime: platformRuntimeBinding(),
	}); err != nil {
		t.Fatalf("ProvisionAgentSession() error = %v", err)
	}
	return platformSession{ID: sessionID, Requests: harness.database.TurnRequests()}
}

func (harness *postgresPlatformHarness) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) (turnexecution.Turn, bool, error) {
	claim, claimed, err := harness.database.TurnSource(inertStoreApplications{}).Claim(ctx, owner, leaseDuration, limit)
	if err != nil || !claimed {
		return nil, false, err
	}
	return claim.Turn, true, nil
}

func (harness *postgresPlatformHarness) ClaimBound(t *testing.T) boundExecution {
	t.Helper()
	applications := &boundStoreApplications{}
	claim, claimed, err := harness.database.TurnSource(applications).Claim(t.Context(), "bound-worker", time.Minute, 8)
	if err != nil || !claimed {
		t.Fatalf("Claim() = %t, %v, want a runnable Turn", claimed, err)
	}
	return boundExecution{Turn: claim.Turn, ledger: applications.Ledger, ports: applications.Ports}
}

func (harness *postgresPlatformHarness) Deliveries() turnexecution.ResultDeliveries {
	return harness.database.ResultDeliveries()
}

func (harness *postgresPlatformHarness) Expired() turnexecution.ExpiredExecutions {
	return harness.database.ExecutionRecovery()
}

func (harness *postgresPlatformHarness) StopJobs() turnexecution.StopJobs {
	return harness.database
}

// RequireRetentionAvailable schedules retention of the Session's owner,
// which nothing of its Turns may refuse any longer.
func (harness *postgresPlatformHarness) RequireRetentionAvailable(t *testing.T, session platformSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var owner store.Owner
	if err := harness.pool.QueryRow(ctx, `
SELECT participant.owner_kind, participant.owner_id
FROM agent_sessions AS session
JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
WHERE session.id = $1`, session.ID).Scan(&owner.Kind, &owner.ID); err != nil {
		t.Fatalf("read the Session owner: %v", err)
	}
	if err := harness.database.ScheduleParticipantRetention(ctx, owner, "conformance-"+uuid.NewString()[:8], time.Now()); err != nil {
		t.Fatalf("ScheduleParticipantRetention() of the Session owner error = %v, want retention available", err)
	}
}

// inertStoreApplications binds an application that conformance never
// launches, as inertApplications does for the memory binding.
type inertStoreApplications struct{}

func (inertStoreApplications) Bind(store.TurnExecution) (turnexecution.TurnApplication, error) {
	return inertApplication{}, nil
}

// boundStoreApplications is inertStoreApplications that keeps the execution it
// was bound to.
type boundStoreApplications struct{ store.TurnExecution }

func (applications *boundStoreApplications) Bind(bound store.TurnExecution) (turnexecution.TurnApplication, error) {
	applications.TurnExecution = bound
	return inertApplication{}, nil
}

func platformRuntimeBinding() runtimeprofile.Binding {
	return runtimeprofile.Binding{Name: "pi-rpc", Version: "v2", ContentSHA256: strings.Repeat("a", 64), Image: "sha256:conformance"}
}

// openCleanStore opens a Store on its own copy of a database with the current
// schema, with routes registered by composition, and a direct pool on the
// same database.
func openCleanStore(t *testing.T, routes ...turnexecution.ResultRoute) (*store.Store, *pgxpool.Pool) {
	t.Helper()
	postgres := startMigratedPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword), 0o600); err != nil {
		t.Fatalf("write database password: %v", err)
	}
	config := store.Config{}
	for _, route := range routes {
		config.ResultRoutes = append(config.ResultRoutes, store.AgentTurnResultRoute(route))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	database, err := store.Open(ctx, postgres.databaseURL(false), passwordFile, config)
	if err != nil {
		t.Fatalf("store.Open(clean baseline) error = %v", err)
	}
	t.Cleanup(database.Close)
	pool, err := pgxpool.New(ctx, postgres.databaseURL(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return database, pool
}

func TestPostgresPreLaunchFinalizationConformance(t *testing.T) {
	t.Parallel()
	runPreLaunchFinalizationConformance(t, newPostgresPlatformHarness)
}

func TestPostgresPreLaunchSubscriptionRecoveryConformance(t *testing.T) {
	t.Parallel()
	runPreLaunchSubscriptionRecoveryConformance(t, newPostgresPlatformHarness)
}
