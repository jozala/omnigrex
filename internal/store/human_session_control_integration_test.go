//go:build integration

package store_test

// Human control of Agent Sessions on owner-keyed bindings: an owner has at
// most one human-controlled Session, a human prompt lease that expired
// without release fails closed, and control never moves while a human prompt
// lease is live or its outcome is uncertain.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
)

func TestHumanControlIsUniquePerOwner(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	fixture, human := prepareHumanControlledSession(t, database, pool, ctx, 93)
	const participantID = "63000000-0000-4000-8000-000000000093"
	const sessionID = "64000000-0000-4000-8000-000000000093"
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, owner_kind, owner_id, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
SELECT $2, $3, $4, runtime_profile_name, runtime_profile_version,
       runtime_profile_content_sha256, runtime_image_digest, $5
FROM agent_sessions WHERE id = $1`, human.ID, participantID, fixture.owner.Kind, fixture.owner.ID,
		"assignment-"+participantID+"/runtime-state"); err != nil {
		t.Fatalf("insert second Agent Participant of the owner: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_session_id, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status, runtime_capabilities
)
SELECT $1::uuid, $2, 1, ($1::uuid)::text, runtime_profile_name, runtime_profile_version,
       runtime_profile_content_sha256, runtime_image_digest, $3, 'ACTIVE', runtime_capabilities
FROM agent_sessions WHERE id = $4`,
		sessionID, participantID, "assignment-"+participantID+"/runtime-state", human.ID); err != nil {
		t.Fatalf("insert second Agent Session of the owner: %v", err)
	}

	if _, err := database.TransferAgentSessionControl(ctx, sessionID, 1, store.SessionControlHuman, "human-2"); !errors.Is(err, store.ErrHumanSessionControlActive) {
		t.Fatalf("second human control transfer error = %v, want ErrHumanSessionControlActive", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_sessions SET control_owner = 'HUMAN' WHERE id = $1`, sessionID); err == nil {
		t.Fatal("database allowed a second human-controlled Session of one owner")
	}
}

func TestHumanPromptAdmissionLeaseEnforcesFencesAndFailsClosedAfterExpiry(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, human := prepareHumanControlledSession(t, databases[0], pool, ctx, 20)
	// pass makes elapsed pass for the lease, so that nothing depends on how fast the
	// test runs.
	pass := func(elapsed time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE agent_sessions SET human_prompt_leased_at = human_prompt_leased_at - $2 * interval '1 second',
    human_prompt_heartbeat_at = human_prompt_heartbeat_at - $2 * interval '1 second',
    human_prompt_lease_expires_at = human_prompt_lease_expires_at - $2 * interval '1 second'
WHERE id = $1`, human.ID, elapsed.Seconds()); err != nil {
			t.Fatalf("pass the time of the human prompt lease: %v", err)
		}
	}

	if _, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision-1, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrAgentSessionControlFenceLost) {
		t.Fatalf("AcquireHumanPromptLease() stale revision error = %v, want ErrAgentSessionControlFenceLost", err)
	}
	if _, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, "stale-runtime", time.Second); !errors.Is(err, store.ErrAgentSessionRuntimeConflict) {
		t.Fatalf("AcquireHumanPromptLease() stale runtime ID error = %v, want ErrAgentSessionRuntimeConflict", err)
	}

	first, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Minute)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() error = %v", err)
	}
	if _, err := databases[1].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("duplicate AcquireHumanPromptLease() error = %v, want ErrHumanPromptLeaseActive", err)
	}
	if err := databases[0].HeartbeatHumanPromptLease(ctx, first, time.Hour); err != nil {
		t.Fatalf("HeartbeatHumanPromptLease() error = %v", err)
	}
	pass(2 * time.Minute)
	if _, err := databases[1].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("TransferAgentSessionControl() during renewed lease error = %v, want ErrHumanPromptLeaseActive", err)
	}
	if err := databases[0].ReleaseHumanPromptLease(ctx, first); err != nil {
		t.Fatalf("ReleaseHumanPromptLease() error = %v", err)
	}

	expiring, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Minute)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() for expiry error = %v", err)
	}
	pass(2 * time.Minute)
	if _, err := databases[1].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrHumanPromptAdmissionUncertain) {
		t.Fatalf("AcquireHumanPromptLease() after expiry error = %v, want ErrHumanPromptAdmissionUncertain", err)
	}
	if err := databases[0].HeartbeatHumanPromptLease(ctx, expiring, time.Second); !errors.Is(err, store.ErrHumanPromptLeaseLost) {
		t.Fatalf("HeartbeatHumanPromptLease() after expiry error = %v, want ErrHumanPromptLeaseLost", err)
	}
	if _, err := databases[1].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); !errors.Is(err, store.ErrHumanPromptAdmissionUncertain) {
		t.Fatalf("TransferAgentSessionControl() after expiry error = %v, want ErrHumanPromptAdmissionUncertain", err)
	}
	if err := databases[0].ReleaseHumanPromptLease(ctx, expiring); err != nil {
		t.Fatalf("ReleaseHumanPromptLease() for exact expired token error = %v", err)
	}

	afterRelease, err := databases[1].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Second)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() after exact release error = %v", err)
	}
	if afterRelease.Token == expiring.Token {
		t.Fatal("new human prompt lease reused the released token")
	}
	if err := databases[1].ReleaseHumanPromptLease(ctx, afterRelease); err != nil {
		t.Fatalf("ReleaseHumanPromptLease() for new lease error = %v", err)
	}
	if _, err := databases[1].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); err != nil {
		t.Fatalf("TransferAgentSessionControl() after exact release error = %v", err)
	}
}

// prepareHumanControlledSession runs one Turn of a fixture owner's Session to
// its consumed result and then transfers the Session to human control.
func prepareHumanControlledSession(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (agentFixture, store.AgentSession) {
	t.Helper()
	fixture := seedAgentSession(t, pool, number)
	lease := acquireAndBindFixtureTurn(t, database, pool, ctx, fixture, "human-runtime")
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", ""); err != nil {
		t.Fatalf("CloseMutationAdmissionWithPromptEvidence() error = %v", err)
	}
	consumeLiveTurn(t, database, ctx, lease, completedLiveTechnicalResult())
	active, err := database.GetAgentSession(ctx, fixture.sessionID)
	if err != nil {
		t.Fatalf("GetAgentSession() before human transfer error = %v", err)
	}
	human, err := database.TransferAgentSessionControl(ctx, active.ID, active.ControlRevision, store.SessionControlHuman, "human-controller")
	if err != nil {
		t.Fatalf("TransferAgentSessionControl() to human error = %v", err)
	}
	return fixture, human
}
