//go:build integration

package store_test

// Human control of Agent Sessions on owner-keyed bindings: a human prompt
// lease that expired without release fails closed, and control never moves
// while a human prompt lease is live or its outcome is uncertain.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
)

func TestHumanPromptAdmissionLeaseEnforcesFencesAndFailsClosedAfterExpiry(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	human := prepareHumanControlledSession(t, databases[0], pool, ctx, 20)

	if _, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision-1, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrAgentSessionControlFenceLost) {
		t.Fatalf("AcquireHumanPromptLease() stale revision error = %v, want ErrAgentSessionControlFenceLost", err)
	}
	if _, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, "stale-runtime", time.Second); !errors.Is(err, store.ErrAgentSessionRuntimeConflict) {
		t.Fatalf("AcquireHumanPromptLease() stale runtime ID error = %v, want ErrAgentSessionRuntimeConflict", err)
	}

	first, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, 80*time.Millisecond)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() error = %v", err)
	}
	if _, err := databases[1].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("duplicate AcquireHumanPromptLease() error = %v, want ErrHumanPromptLeaseActive", err)
	}
	if err := databases[0].HeartbeatHumanPromptLease(ctx, first, 180*time.Millisecond); err != nil {
		t.Fatalf("HeartbeatHumanPromptLease() error = %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := databases[1].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("TransferAgentSessionControl() during renewed lease error = %v, want ErrHumanPromptLeaseActive", err)
	}
	if err := databases[0].ReleaseHumanPromptLease(ctx, first); err != nil {
		t.Fatalf("ReleaseHumanPromptLease() error = %v", err)
	}

	expiring, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, 40*time.Millisecond)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() for expiry error = %v", err)
	}
	time.Sleep(80 * time.Millisecond)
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
func prepareHumanControlledSession(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) store.AgentSession {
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
	return human
}
