package configurabletarget_test

// Phase-two slice V7 fix round 4 on the composed memory target, whose
// Participant retention a test models as the platform keeps it
// (modelledRetention): a closure schedules a retention only when a live
// Participant was provisioned on the platform, which is when a submit_turn
// of an activation running it was tried or ended DONE. A Participant that
// an Attempt merely appended, and whose first Turn submission was never
// tried, is no live Participant: the platform holds nothing of it (Q2).

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// startedLabel is the label the development Stage of startedSkeleton adds
// when it starts.
const startedLabel = "work:started"

// startedSkeleton is the walking skeleton whose development Stage adds the
// startedLabel when it starts, ahead of its Turn submission.
var startedSkeleton = strings.Replace(walkingSkeleton, "    profile: developer\n",
	"    profile: developer\n    on_start:\n      - github_label_add: "+startedLabel+"\n", 1)

// holdStartedLabel has the maintainer remove the startedLabel that
// Attempt 1 added, and makes every further addition of it fail, so the
// development Stage's on_start action backs off ahead of its Turn
// submission.
func holdStartedLabel(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.RemoveLabel(maintainer, issue, startedLabel)
	run.Step()
	run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: startedLabel, Status: http.StatusBadGateway, Times: -1,
	})
}

// wantRepointedBeforeItsSubmission checks the Work Item after the rebind
// that followed the collection of collected: the rebind's release of the
// retention is DONE and retired collected, and Attempt 2 runs development
// on a new Participant whose Turn submission was never tried.
func wantRepointedBeforeItsSubmission(t *testing.T, item repository.WorkItem, collected repository.Participant) {
	t.Helper()
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectDone {
		t.Fatalf("release_retention effects = %+v, want the rebind's one DONE", releases)
	}
	if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptActive {
		t.Fatalf("Attempts = %s, want the rebound Attempt 2 ACTIVE", described(item.Attempts))
	}
	repointed := item.Attempts[1].Activations[0].Participant
	retired := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == collected.ID })
	if repointed == collected.ID || retired < 0 || !item.Participants[retired].Retired {
		t.Fatalf("Participants = %+v, Attempt 2 on %s, want %s retired as collected and development re-pointed to a new Participant", item.Participants, repointed, collected.ID)
	}
	for _, submission := range effectsOf(item, "submit_turn") {
		if submission.Attempt == 2 && (submission.Tries > 0 || submission.State == repository.EffectDone) {
			t.Fatalf("submit_turn effect %+v, want Attempt 2's Turn submission untried", submission)
		}
	}
}

// Q2 (N-1): a closure before Attempt 2's first Turn submission of a
// re-pointed Participant schedules no retention bound to fail. Attempt 1
// completes and the closure schedules the retention, which the platform
// collects while the Issue is closed. The rebind after the reopen releases
// the retention, DONE, which retires the collected Participant, and Attempt
// 2 re-points development to a new Participant; its on_start label fails,
// so its Turn submission is never tried. The maintainer closes the Issue
// again: the Work Item has no Participant the platform holds, so the
// closure asks the platform for no retention, and nothing fails.
func TestAClosureBeforeTheRepointedParticipantsSubmissionSchedulesNoRetention(t *testing.T) {
	run, maintainer, issue, composed, retention, logged := modelledRun(t, startedSkeleton)
	collected := completedClosedReopened(t, run, maintainer, issue, composed, retention)
	retention.authorize(t)
	retention.finish(t)
	holdStartedLabel(run, maintainer, issue)

	rebindNow(run, maintainer, issue)
	wantRepointedBeforeItsSubmission(t, composedWorkItem(t, composed), collected)
	scheduled := retention.scheduled()
	run.CloseIssue(maintainer, issue)
	run.Step()
	settleForADay(run)

	item := composedWorkItem(t, composed)
	wantCancelled(t, item)
	if got := retention.scheduled(); got != scheduled {
		t.Errorf("retention schedulings grew from %d to %d, want none: no Participant of the Work Item is live on the platform", scheduled, got)
	}
	wantNothingBoundToFail(t, item, retention, logged)
	wantStatuses(t, retention, generationCollected)
}
