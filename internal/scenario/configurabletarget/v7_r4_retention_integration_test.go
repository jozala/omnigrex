//go:build integration

package configurabletarget_test

// Phase-two slice V7 fix round 4 on the PostgreSQL platform, which keeps
// the retention generations of a Work Item's Participants and refuses to
// schedule one for an owner without a live Participant: a closure before
// the first Turn submission of a re-pointed Participant schedules no
// generation bound to fail (Q2), and the round-3 M14 pin, a closure before
// an untried release of the retention, holds on the platform too (IN-6).

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Q2 (N-1) on the platform: the collector collected the Work Item's
// Participant while the Issue was closed; the rebind after the reopen
// releases the retention, DONE, which retires the collected Participant,
// and Attempt 2 re-points development to a new Participant whose on_start
// label fails, so its Turn submission is never tried and the platform never
// provisions it. The maintainer closes the Issue again: no retain_participants
// effect fails, and the collected generation stays the Work Item's only one.
func TestAClosureBeforeTheRepointedParticipantsSubmissionSchedulesNothingOnThePlatform(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, startedSkeleton)
	job, targets, collected := completedThenCollecting(t, run)
	if err := job.Finalize(t.Context(), targets); err != nil {
		t.Fatalf("finalize the collection: %v", err)
	}
	holdStartedLabel(run.Run, run.maintainer, run.issue)

	rebindNow(run.Run, run.maintainer, run.issue)
	wantRepointedBeforeItsSubmission(t, run.workItem(t), collected)
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settleForADay(run.Run)

	item := run.workItem(t)
	wantCancelled(t, item)
	wantNoFailedRetention(t, item)
	if retained := retainEffects(item); len(retained) != 1 {
		t.Errorf("retain effects = %+v, want the first closure's only: the platform holds no live Participant of the Work Item", retained)
	}
	wantGenerations(t, run.generations(t), "COLLECTED")
}

// IN-6 (M14 pin) on the platform: a closure skips a release of the
// retention that was never tried, which never took effect, and schedules no
// other retention beside the one it would have released. The first
// closure's scheduling is busy, so its retain_participants effect backs off
// at the head of the Work Item's effects; the rebind's release, queued
// behind it, is untried when the maintainer closes the Issue again. The
// release is SKIPPED, and once the platform is no longer busy, the first
// closure's generation is the Work Item's one, SCHEDULED: the skipped
// release never cancelled it.
func TestAClosureBeforeAnUntriedReleaseSchedulesNoOtherGenerationOnThePlatform(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, walkingSkeleton)
	run.probe.HoldRetentionBusy(true)
	scriptProposal(run.Run)
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	settle(run.Run)
	closeAndReopen(run.Run, run.maintainer, run.issue)

	rebind(run.Run, run.maintainer, run.issue)
	if releases := effectsOf(run.workItem(t), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries != 0 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING and untried behind the busy retention", releases)
	}
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settle(run.Run)
	run.probe.HoldRetentionBusy(false)
	settleForADay(run.Run)

	item := run.workItem(t)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectSkipped || releases[0].Tries != 0 {
		t.Errorf("release_retention effects = %+v, want the untried one SKIPPED by the closure", releases)
	}
	if retained := retainEffects(item); len(retained) != 1 || retained[0].State != repository.EffectDone {
		t.Errorf("retain effects = %+v, want the first closure's only, DONE", retained)
	}
	wantGenerations(t, run.generations(t), "SCHEDULED")
}
