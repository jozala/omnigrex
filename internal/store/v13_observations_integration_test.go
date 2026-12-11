//go:build integration

package store_test

// Phase-two slice V13 (plan section 3.15, LL4): the store supplies the
// durable counts of the configurable coordinator in the same read-only
// snapshot as every other durable gauge (ObserveDurableState). Written from
// the plan before the implementation.
//
// Expected API: telemetry.DurableState gains
//
//	// Attempts counts the latest Attempt of each Work Item by its state:
//	// ACTIVE, COMPLETED, HUMAN_HANDOFF, or CANCELLED.
//	Attempts map[string]int64
//
// and Pending gains two categories:
//
//   - coordinator_results: due result-ready jobs whose Turn result awaits
//     the coordinator's consumption (available, due, with attempts left,
//     unclaimed), aged from their availability;
//   - coordinator_effects: due coordinator effects, by the effect worker's
//     own rule: the next PENDING effect of a Work Item's queue, due, and
//     unclaimed, never one queued behind another PENDING effect or behind a
//     FAILED effect that blocks its active Attempt, aged from when it became
//     due (its retry time when it has one).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/store"
)

var v13Definition = func() repository.DefinitionSnapshot {
	canonical := `{"name":"x","stages":{"development":{"profile":"developer"}},"version":1}`
	digest := sha256.Sum256([]byte(canonical))
	return repository.DefinitionSnapshot{Hash: hex.EncodeToString(digest[:]), Canonical: []byte(canonical)}
}()

// v13Fixture stores coordinator Work Items through the repositories, as
// the coordinator does.
type v13Fixture struct {
	t            *testing.T
	repositories repository.Repositories
	issues       int
}

func newV13Fixture(t *testing.T, database *store.Store) *v13Fixture {
	t.Helper()
	repositories := database.CoordinatorRepositories()
	if err := repositories.Snapshots.Put(t.Context(), v13Definition); err != nil {
		t.Fatal(err)
	}
	return &v13Fixture{t: t, repositories: repositories}
}

func (f *v13Fixture) create(id string) repository.WorkItem {
	f.t.Helper()
	f.issues++
	created, err := f.repositories.WorkItems.Create(f.t.Context(), repository.WorkItem{
		ID: id, Workflow: "x",
		Subject: json.RawMessage(fmt.Sprintf(`{"integration":"github","issue_id":%d,"repository_id":9123}`, 1000+f.issues)),
	})
	if err != nil {
		f.t.Fatalf("Create(%s) error = %v", id, err)
	}
	return created
}

func (f *v13Fixture) save(item repository.WorkItem) repository.WorkItem {
	f.t.Helper()
	saved, err := f.repositories.WorkItems.Save(f.t.Context(), item)
	if err != nil {
		f.t.Fatalf("Save(%s) error = %v", item.ID, err)
	}
	return saved
}

// v13Attempt is Attempt number, ACTIVE, with its active development
// activation activation-<number> of Turn request turn-request-<number>.
func v13Attempt(number int) repository.Attempt {
	suffix := fmt.Sprint(number)
	return repository.Attempt{
		Number: number, Definition: v13Definition.Hash, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		State: repository.AttemptActive, CompletedLabel: "omnigrex:completed", HandoffLabel: "omnigrex:human-handoff",
		Activations: []repository.Activation{{
			ID: "activation-" + suffix, Stage: "development", Trigger: "workflow.started", State: repository.ActivationActive,
			Participant: "participant-developer", TurnRequestID: "turn-request-" + suffix,
		}},
	}
}

// active stores a new Work Item whose Attempt 1 is ACTIVE with effects.
func (f *v13Fixture) active(id string, effects ...repository.Effect) repository.WorkItem {
	f.t.Helper()
	item := f.create(id)
	item.Participants = []repository.Participant{{ID: "participant-developer", Profile: "developer", SessionID: "session-" + id}}
	item.Attempts = []repository.Attempt{v13Attempt(1)}
	item.Effects = effects
	return f.save(item)
}

// handOff stores the Human Handoff of item's latest Attempt.
func (f *v13Fixture) handOff(item repository.WorkItem) repository.WorkItem {
	f.t.Helper()
	latest := &item.Attempts[len(item.Attempts)-1]
	latest.Activations[0].State = repository.ActivationEnded
	latest.State = repository.AttemptHumanHandoff
	latest.Handoff = &repository.Handoff{Cause: repository.HandoffNoOutcome, Activation: latest.Activations[0].ID, Detail: "The Turn completed without an accepted outcome declaration."}
	return f.save(item)
}

func (f *v13Fixture) complete(item repository.WorkItem) repository.WorkItem {
	f.t.Helper()
	activation := &item.Attempts[0].Activations[0]
	activation.State = repository.ActivationEnded
	activation.Outcome, activation.OutcomeHead = "published", "cccccccccccccccccccccccccccccccccccccccc"
	activation.OutcomeSummary, activation.OutcomeOperation = "Added the greeting.", "operation-1"
	item = f.save(item)
	item.Attempts[0].State = repository.AttemptCompleted
	return f.save(item)
}

func (f *v13Fixture) cancel(item repository.WorkItem) repository.WorkItem {
	f.t.Helper()
	item.Attempts[0].Activations[0].State = repository.ActivationEnded
	item.Attempts[0].State = repository.AttemptCancelled
	item.Closed = true
	return f.save(item)
}

func v13Effect(id string, state repository.EffectState) repository.Effect {
	return repository.Effect{ID: id, Attempt: 1, Activation: "activation-1", Kind: "github_label_add", Value: "work:" + id, State: state}
}

// attempt-state-gauge: the latest Attempt of each Work Item counts once, by
// its state; an earlier Attempt and a Work Item without an Attempt count
// nothing.
func TestDurableObservationsCountTheLatestAttemptOfEachWorkItemByState(t *testing.T) {
	database, _ := openCleanStore(t, coordinator.ResultRoute)
	ctx := t.Context()
	state, err := database.ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ACTIVE", "COMPLETED", "HUMAN_HANDOFF", "CANCELLED"} {
		if state.Attempts[name] != 0 {
			t.Fatalf("Attempts of an empty store = %v, want none", state.Attempts)
		}
	}

	f := newV13Fixture(t, database)
	resumed := f.handOff(f.active("work-item-resumed"))
	resumed.Attempts = append(resumed.Attempts, v13Attempt(2))
	f.save(resumed)
	f.complete(f.active("work-item-completed"))
	f.handOff(f.active("work-item-handed-off"))
	f.cancel(f.active("work-item-cancelled"))
	f.create("work-item-without-attempt")

	state, err = database.ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"ACTIVE": 1, "COMPLETED": 1, "HUMAN_HANDOFF": 1, "CANCELLED": 1}
	if !maps.Equal(state.Attempts, want) {
		t.Fatalf("Attempts = %v, want %v: the latest Attempt of each Work Item by its state", state.Attempts, want)
	}
}

// coordinator-pending-work-reported, effects: only the effects the effect
// worker would run now are pending, aged from when they became due.
func TestDurableObservationsReportDueCoordinatorEffects(t *testing.T) {
	database, _ := openCleanStore(t, coordinator.ResultRoute)
	ctx := t.Context()
	f := newV13Fixture(t, database)
	now := time.Now()

	// Due now, with an effect queued behind it that is not due yet.
	f.active("work-item-queue", v13Effect("effect-1", repository.EffectPending), v13Effect("effect-2", repository.EffectPending))
	// A retry scheduled for later is not due.
	scheduled := v13Effect("effect-1", repository.EffectPending)
	scheduled.Tries, scheduled.LastError, scheduled.NotBefore = 1, "GitHub answered 502", now.Add(time.Hour)
	f.active("work-item-scheduled", scheduled)
	// A claimed effect is not pending.
	claimed := v13Effect("effect-1", repository.EffectPending)
	claimed.Tries, claimed.ClaimedUntil = 1, now.Add(time.Minute)
	f.active("work-item-claimed", claimed)
	// A retry that became due ten minutes ago is pending since then.
	overdue := v13Effect("effect-1", repository.EffectPending)
	overdue.Tries, overdue.LastError, overdue.NotBefore = 2, "GitHub answered 502", now.Add(-10*time.Minute)
	f.active("work-item-overdue", overdue)
	// An effect queued behind a FAILED effect of its active Attempt is
	// blocked until the Attempt hands off.
	failed := v13Effect("effect-1", repository.EffectFailed)
	failed.Tries, failed.LastError, failed.FinishedAt = 8, "the label could not be added", now.Add(-time.Hour)
	f.active("work-item-blocked", failed, v13Effect("effect-2", repository.EffectPending))

	state, err := database.ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	effects := state.Pending["coordinator_effects"]
	if effects.Count != 2 || effects.OldestSeconds < 599 || effects.OldestSeconds > 900 {
		t.Fatalf("coordinator_effects = %+v, want the two due effects, the oldest due for ten minutes", effects)
	}
	if results := state.Pending["coordinator_results"]; results.Count != 0 || results.OldestSeconds != 0 {
		t.Fatalf("coordinator_results without a published result = %+v, want none", results)
	}
}

// coordinator-pending-work-reported, results: a published Turn result of
// the coordinator's route is pending until the coordinator claims it,
// aged from its availability.
func TestDurableObservationsReportDueCoordinatorResults(t *testing.T) {
	database, pool := openCleanStore(t, coordinator.ResultRoute)
	ctx := t.Context()
	fixture := seedAgentSession(t, pool, 1301)
	admitted, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixtureTurnSpec{SessionID: fixture.sessionID, Route: coordinator.ResultRoute})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, admitted), admitted.ControlRevision, "v13-runtime", time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	bound := bindGatewayTurn(t, database, lease)
	if err := bound.Turn.OpenMutationAdmission(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "", "FAILURE"); err != nil {
		t.Fatal(err)
	}
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	if _, err := pool.Exec(ctx, `UPDATE jobs SET available_at = clock_timestamp() - interval '10 minutes' WHERE id = $1`, published.ResultJobID); err != nil {
		t.Fatal(err)
	}

	state, err := database.ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	results := state.Pending["coordinator_results"]
	if results.Count != 1 || results.OldestSeconds < 599 || results.OldestSeconds > 900 {
		t.Fatalf("coordinator_results = %+v, want the published result, available for ten minutes", results)
	}

	_, claimed, err := database.ResultDeliveries().ClaimResult(ctx, coordinator.ResultRoute, "v13-observer", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimResult() = %t, %v, want the published result claimed", claimed, err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if results := state.Pending["coordinator_results"]; results.Count != 0 || results.OldestSeconds != 0 {
		t.Fatalf("coordinator_results with the result claimed = %+v, want none", results)
	}
}
