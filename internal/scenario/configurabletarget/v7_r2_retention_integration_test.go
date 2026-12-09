//go:build integration

package configurabletarget_test

// Phase-two slice V7 fix round 2 on the PostgreSQL platform, which keeps
// the retention generations of a Work Item's Participants and collects
// them: the rebind after the reopen of a collected Work Item goes through
// V5's reactivation (I1, M1), a collection in progress is retried, and a
// closure again before the rebind's release took effect neither releases
// nor schedules another generation (M14). The scenario clock moves the
// persisted times, so a retention deadline passes, and the test collects
// as the platform's collector does.

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/retention"
)

// pastTheRetention moves the clock past the targets' retention of an ended
// Work Item's Participants.
const pastTheRetention = 31 * 24 * time.Hour

// authorizeCollection claims the due collection of the Work Item's
// retention generation and authorizes it, as the platform's collector does
// before it removes the retained state.
func authorizeCollection(t *testing.T, run retentionRun) (retention.CollectionJob, []retention.CleanupTarget) {
	t.Helper()
	job, claimed, err := run.probe.Database().ParticipantCollections().ClaimCollection(t.Context(), "v7-test-collector", time.Hour)
	if err != nil || !claimed {
		t.Fatalf("claim the Work Item's collection = (%t, %v), want it due", claimed, err)
	}
	targets, err := job.Authorize(t.Context())
	if err != nil {
		t.Fatalf("authorize the collection: %v", err)
	}
	return job, targets
}

// finishCollection finishes the authorized collection as the platform's
// collector does when its lease expired while the collection was in
// progress, as it does across the scenario clock's shift of the persisted
// times: once the job is reclaimed, the collector claims it again,
// authorizes the generation it had authorized, and removes the retained
// state.
func finishCollection(t *testing.T, run retentionRun) {
	t.Helper()
	run.AdvanceClock(24 * time.Hour)
	job, targets := authorizeCollection(t, run)
	if err := job.Finalize(t.Context(), targets); err != nil {
		t.Fatalf("finalize the collection: %v", err)
	}
}

// completedThenCollecting completes Attempt 1, closes and reopens the
// Issue, and lets the retention's deadline pass, and returns the
// authorized collection of the Work Item's Participants and its one
// developer Participant.
func completedThenCollecting(t *testing.T, run retentionRun) (retention.CollectionJob, []retention.CleanupTarget, repository.Participant) {
	t.Helper()
	scriptProposal(run.Run)
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	settle(run.Run)
	closeAndReopen(run.Run, run.maintainer, run.issue)
	wantGenerations(t, run.generations(t), "SCHEDULED")
	item := run.workItem(t)
	if len(item.Participants) != 1 {
		t.Fatalf("Participants = %+v, want the one developer Participant", item.Participants)
	}
	run.AdvanceClock(pastTheRetention)
	job, targets := authorizeCollection(t, run)
	return job, targets, item.Participants[0]
}

// wantLiveSession checks that the Participant of the activation has a live
// Agent Session on the platform.
func wantLiveSession(t *testing.T, run retentionRun, item repository.WorkItem, activation repository.Activation) {
	t.Helper()
	for _, participant := range item.Participants {
		if participant.ID != activation.Participant {
			continue
		}
		if session, err := run.probe.Database().GetAgentSession(t.Context(), participant.SessionID); err != nil || session.Status == "DELETED" {
			t.Errorf("Agent Session of %s = (%+v, %v), want it live", participant.ID, session, err)
		}
		return
	}
	t.Errorf("Participants = %+v, want the activation's %s", item.Participants, activation.Participant)
}

// I1 / M1 on the platform: the collector removed the retained state of the
// Work Item's Participant while the Issue was closed. The rebind after the
// reopen retires the collected Participant, and Attempt 2 runs development
// on a new identity with a fresh, live Agent Session and completes.
func TestARebindAfterTheCollectionRunsANewParticipantOnThePlatform(t *testing.T) {
	run := newRetentionRun(t, walkingSkeleton)
	job, targets, collected := completedThenCollecting(t, run)
	if err := job.Finalize(t.Context(), targets); err != nil {
		t.Fatalf("finalize the collection: %v", err)
	}
	if session, err := run.probe.Database().GetAgentSession(t.Context(), collected.SessionID); err != nil || session.Status != "DELETED" {
		t.Fatalf("collected Agent Session = (%+v, %v), want it DELETED before the rebind", session, err)
	}

	scriptPublication(run.Run, "Published the greeting again.")
	rebind(run.Run, run.maintainer, run.issue)

	item := run.workItem(t)
	wantRebound(t, item)
	wantNewIdentity(t, item, item.Attempts[1].Activations[0], collected)
	wantLiveSession(t, run, item, item.Attempts[1].Activations[0])
	wantGenerations(t, run.generations(t), "COLLECTED")
}

// I1 / M1 on the platform: a collection already authorized when the rebind
// starts Attempt 2 cannot be cancelled; the release of the retention is
// retried until the collection finished, then retires the collected
// Participant, and Attempt 2 completes on a new identity without a Human
// Handoff.
func TestARebindDuringAnAuthorizedCollectionRetriesUntilItFinished(t *testing.T) {
	run := newRetentionRun(t, walkingSkeleton)
	_, _, collected := completedThenCollecting(t, run)

	scriptPublication(run.Run, "Published the greeting again.")
	rebind(run.Run, run.maintainer, run.issue)
	if releases := effectsOf(run.workItem(t), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING while the collection is authorized", releases)
	}
	finishCollection(t, run)
	for range 12 {
		run.AdvanceClock(5 * time.Minute)
		run.Step()
	}

	item := run.workItem(t)
	wantRebound(t, item)
	wantNewIdentity(t, item, item.Attempts[1].Activations[0], collected)
	wantLiveSession(t, run, item, item.Attempts[1].Activations[0])
	wantGenerations(t, run.generations(t), "COLLECTED")
}

// M14 on the platform: the Issue is closed again while the rebind's
// release of the retention waits for an authorized collection. The closure
// cancels Attempt 2 and skips the release; the collection finishes, and the
// first closure's generation, which nothing released, is the Work Item's
// only one. Pinned outcome: one generation, COLLECTED, one
// retain_participants effect, and the collected Participant collected once.
func TestAClosureBeforeTheRebindsReleaseKeepsTheOneGeneration(t *testing.T) {
	run := newRetentionRun(t, walkingSkeleton)
	_, _, collected := completedThenCollecting(t, run)

	scriptPublication(run.Run, "Published the greeting again.")
	rebind(run.Run, run.maintainer, run.issue)
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settle(run.Run)
	finishCollection(t, run)
	settleForADay(run.Run)

	item := run.workItem(t)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectSkipped {
		t.Errorf("release_retention effects = %+v, want the rebind's one SKIPPED by the closure", releases)
	}
	if retained := retainEffects(item); len(retained) != 1 {
		t.Errorf("retain effects = %+v, want the first closure's only", retained)
	}
	wantGenerations(t, run.generations(t), "COLLECTED")
	if _, claimed, err := run.probe.Database().ParticipantCollections().ClaimCollection(t.Context(), "v7-test-collector", time.Hour); err != nil || claimed {
		t.Errorf("a further collection claimed = (%t, %v), want none: %s is collected once", claimed, err, collected.ID)
	}
}
