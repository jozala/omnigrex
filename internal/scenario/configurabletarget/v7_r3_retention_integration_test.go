//go:build integration

package configurabletarget_test

// Phase-two slice V7 fix round 3 on the PostgreSQL platform, which keeps
// the retention generations of a Work Item's Participants and collects
// them: a release of the retention that was tried and may have taken
// effect is never skipped by a closure, which then schedules a new
// generation after it (P1), and a closure schedules no generation bound to
// fail, after a release that failed for good or once every Participant
// retired as collected (P5). The platform refuses to schedule a generation
// beside a live one, or for an owner without a live Participant.

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// completedClosedReopenedOnThePlatform completes Attempt 1, closes the
// Issue, which schedules the retention generation of its one Participant,
// and reopens it, and returns that Participant.
func completedClosedReopenedOnThePlatform(t *testing.T, run retentionRun) repository.Participant {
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
	return item.Participants[0]
}

// wantNoFailedRetention checks that no retain_participants effect FAILED.
func wantNoFailedRetention(t *testing.T, item repository.WorkItem) {
	t.Helper()
	for _, effect := range retainEffects(item) {
		if effect.State == repository.EffectFailed {
			t.Errorf("retain_participants effect %+v FAILED, want none bound to fail", effect)
		}
	}
}

// wantCollectedOnce checks that no further collection of the Work Item is
// due.
func wantCollectedOnce(t *testing.T, run retentionRun) {
	t.Helper()
	if _, claimed, err := run.probe.Database().ParticipantCollections().ClaimCollection(t.Context(), "v7-test-collector", time.Hour); err != nil || claimed {
		t.Errorf("a further collection claimed = (%t, %v), want none: the Participants are collected once", claimed, err)
	}
}

// P1 (I-1) on the platform: the rebind's release cancels the closure's
// generation, and its answer is lost, so the release backs off; the
// maintainer closes the Issue again. The release runs to its end, DONE,
// and the closure schedules a new generation after it, which the
// collector collects once its deadline passed.
func TestAClosureAfterATriedReleaseSchedulesANewGenerationOnThePlatform(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, walkingSkeleton)
	retained := completedClosedReopenedOnThePlatform(t, run)
	run.probe.LoseReactivationResponse()

	rebindNow(run.Run, run.maintainer, run.issue)
	if releases := effectsOf(run.workItem(t), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries != 1 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING after the try whose answer was lost", releases)
	}
	wantGenerations(t, run.generations(t), "CANCELLED")
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settleForADay(run.Run)

	item := run.workItem(t)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectDone {
		t.Errorf("release_retention effects = %+v, want the tried one DONE, not skipped", releases)
	}
	if retained := retainEffects(item); len(retained) != 2 || retained[1].State != repository.EffectDone {
		t.Errorf("retain effects = %+v, want the second closure's DONE beside the first's", retained)
	}
	wantGenerations(t, run.generations(t), "CANCELLED", "SCHEDULED")

	run.AdvanceClock(pastTheRetention)
	job, targets := authorizeCollection(t, run)
	if err := job.Finalize(t.Context(), targets); err != nil {
		t.Fatalf("finalize the collection: %v", err)
	}
	wantGenerations(t, run.generations(t), "CANCELLED", "COLLECTED")
	if session, err := run.probe.Database().GetAgentSession(t.Context(), retained.SessionID); err != nil || session.Status != "DELETED" {
		t.Errorf("Agent Session of %s = (%+v, %v), want it collected", retained.ID, session, err)
	}
	wantCollectedOnce(t, run)
}

// P5 (N-4) on the platform: after a release that failed for good, a
// closure schedules no generation bound to fail. The rebind's release
// meets an authorized collection for longer than its tries, so Attempt 2
// moves to Human Handoff (EFFECT_FAILED). The maintainer then closes the
// Issue, while the collection is still in progress, or once it finished.
func TestAClosureAfterAReleaseThatFailedForGoodSchedulesNothingOnThePlatform(t *testing.T) {
	t.Parallel()
	for name, finished := range map[string]bool{"collection in progress": false, "collection finished": true} {
		t.Run(name, func(t *testing.T) {
			run := newRetentionRun(t, walkingSkeleton)
			completedThenCollecting(t, run)

			rebindNow(run.Run, run.maintainer, run.issue)
			settleForADay(run.Run)
			if item := run.workItem(t); len(item.Attempts) != 2 || item.Attempts[1].Handoff == nil || item.Attempts[1].Handoff.Cause != repository.HandoffEffectFailed {
				t.Fatalf("Attempts = %s, want the rebound Attempt 2 in Human Handoff for EFFECT_FAILED", described(item.Attempts))
			}
			if finished {
				finishCollection(t, run)
			}
			run.CloseIssue(run.maintainer, run.issue)
			run.Step()
			settleForADay(run.Run)

			item := run.workItem(t)
			if !item.Closed {
				t.Fatalf("Work Item = %+v, want it closed", item)
			}
			wantNoFailedRetention(t, item)
			if !finished {
				finishCollection(t, run)
			}
			wantGenerations(t, run.generations(t), "COLLECTED")
			wantCollectedOnce(t, run)
		})
	}
}

// P1 and P5 on the platform (the round-2 M14 scenario, whose release was
// tried): the Issue is closed again while the rebind's release of the
// retention waits for an authorized collection. The release is not
// skipped: once the collection finished, it is DONE and retires the
// collected Participant, so the Work Item has no live Participant, and the
// closure schedules nothing bound to fail. The one generation is
// COLLECTED, and the Participant is collected once.
func TestAClosureDuringTheReleaseRetiresTheCollectedParticipantOnThePlatform(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, walkingSkeleton)
	_, _, collected := completedThenCollecting(t, run)

	rebindNow(run.Run, run.maintainer, run.issue)
	if releases := effectsOf(run.workItem(t), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries == 0 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING after a try during the collection", releases)
	}
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settle(run.Run)
	finishCollection(t, run)
	settleForADay(run.Run)

	item := run.workItem(t)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectDone {
		t.Errorf("release_retention effects = %+v, want the tried one DONE once the collection finished", releases)
	}
	for _, participant := range item.Participants {
		if participant.ID == collected.ID && !participant.Retired {
			t.Errorf("Participant %+v, want it retired as collected by the release", participant)
		}
	}
	wantNoFailedRetention(t, item)
	wantGenerations(t, run.generations(t), "COLLECTED")
	wantCollectedOnce(t, run)
}

// P1 and P5 on the platform: a release tried during an authorized
// collection that outlasts its tries after the closure runs to its end,
// FAILED, and the closure schedules nothing bound to fail beside the
// generation it could not release.
func TestAClosureDuringAReleaseThatThenFailsForGoodSchedulesNothingOnThePlatform(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, walkingSkeleton)
	completedThenCollecting(t, run)

	rebindNow(run.Run, run.maintainer, run.issue)
	if releases := effectsOf(run.workItem(t), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries == 0 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING after a try during the collection", releases)
	}
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settleForADay(run.Run)

	item := run.workItem(t)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectFailed {
		t.Errorf("release_retention effects = %+v, want the tried one run to its end, FAILED", releases)
	}
	wantNoFailedRetention(t, item)
	finishCollection(t, run)
	wantGenerations(t, run.generations(t), "COLLECTED")
	wantCollectedOnce(t, run)
}
