package configurabletarget_test

// Phase-two slice V7 fix round 4 on the composed memory target, whose
// Participant retention a test models as the platform keeps it
// (modelledRetention): a closure schedules a retention only when a live
// Participant was provisioned on the platform, which is when a submit_turn
// of an activation running it was tried or ended DONE. A Participant that
// an Attempt merely appended, and whose first Turn submission was never
// tried, is no live Participant: the platform holds nothing of it (Q2).

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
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
	t.Parallel()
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

// errLaunchFailed is a launch of a claimed Turn that fails before its
// prompt is prepared.
var errLaunchFailed = errors.New("the Runtime Process could not be launched")

// failingLaunches fails the failAt-th launch of the coordinator's claimed
// Turns, counted from 1, and counts every launch.
type failingLaunches struct {
	failAt int

	mutex    sync.Mutex
	launches int
}

func (failing *failingLaunches) wrap(application turnexecution.TurnApplication) turnexecution.TurnApplication {
	return failingApplication{TurnApplication: application, failing: failing}
}

func (failing *failingLaunches) count() int {
	failing.mutex.Lock()
	defer failing.mutex.Unlock()
	return failing.launches
}

type failingApplication struct {
	turnexecution.TurnApplication
	failing *failingLaunches
}

func (application failingApplication) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	application.failing.mutex.Lock()
	application.failing.launches++
	launch := application.failing.launches
	application.failing.mutex.Unlock()
	if launch == application.failing.failAt {
		return turnexecution.LaunchIntent{}, errLaunchFailed
	}
	return application.TurnApplication.Launch(ctx)
}

// stepThroughFailures steps the Run past the result retry delay and any
// backoff of an hour, through worker steps that fail, as a failed launch
// fails the execution worker's step, which StepOthers returns rather than
// failing the test.
func stepThroughFailures(run *scenario.Run) {
	_ = run.StepOthers(context.Background())
	for range 12 {
		run.AdvanceClock(5 * time.Minute)
		_ = run.StepOthers(context.Background())
	}
}

// I-A (V7 r4 integrity review, pin of Q1): an infrastructure retry is given
// the human input of the Turns of every request along its RetryOf chain,
// not only of the request it retries. Development asks and waits; the
// maintainer's answer continues it, and the continued Turn is given the
// answer and crashes. Its retry r1 fails at its launch, before its prompt
// is prepared, so r1 was given nothing. The second retry r2 is still given
// the answer, assesses it, and completes the Attempt.
func TestASecondRetryIsGivenTheInputAlongTheWholeRetryChain(t *testing.T) {
	t.Parallel()
	failing := &failingLaunches{failAt: 3}
	composed := &composition{
		configure:   func(config *configurabletarget.Composition) { config.Core.InfrastructureRetryLimit = 2 },
		application: failing.wrap,
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(clarifyingWorkflow))
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
	run.Script(baseline.Developer, scriptedagent.Crash())
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	stepThroughFailures(run)
	run.Comment(maintainer, issue, baseline.Answer)
	stepThroughFailures(run)
	settleForADay(run)

	if launches := failing.count(); launches != 4 {
		t.Fatalf("launches = %d, want the asking Turn's, the continued Turn's, the failed retry's, and the second retry's", launches)
	}
	turns := run.AgentTurns()
	if len(turns) != 3 {
		t.Fatalf("agent Turns = %d, want the asking Turn, the continued one, and the second retry", len(turns))
	}
	wantRetryGivenTheRetriedTurnsInput(t, turns[1], turns[2], 1)
	item := composedWorkItem(t, composed)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
		t.Fatalf("Attempts = %s, want Attempt 1 COMPLETED by the second retry, not handed off", described(item.Attempts))
	}
	development := activationsOf(item.Attempts[0], "development")
	continued := development[0].ID + ".1"
	if len(development) != 1 || development[0].TurnRequestID != repository.RetryRequest(repository.RetryRequest(continued)) || development[0].Outcome != baseline.OutcomePublished {
		t.Errorf("development = %+v, want its continued Turn retried twice and the second retry to declare published", development)
	}
}

// N-A (V7 r4 integrity review, pin of Q2's "tried" half): a Participant
// whose only Turn submission was tried counts as live, since the platform
// may have provisioned it, even when the submission is backing off and the
// closure skips it. Every Turn submission fails, so development's first
// one backs off after its try; the maintainer closes the Issue, which
// skips the backing-off submission and still schedules the retention of
// the Participant.
func TestAClosureAfterATriedSubmissionStillSchedulesTheRetention(t *testing.T) {
	t.Parallel()
	retention, logged := &modelledRetention{}, &recordedLog{}
	composed := &composition{
		configure: func(config *configurabletarget.Composition) {
			config.Core.Retention = retention
			config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
		},
		turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
			return failingSubmissions{TurnRequests: inner}
		},
	}
	retention.composed = composed
	run, maintainer, issue := composedRun(t, composed, workflowFile(walkingSkeleton))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	item := composedWorkItem(t, composed)
	if submits := effectsOf(item, "submit_turn"); len(submits) != 1 || submits[0].State != repository.EffectPending || submits[0].Tries == 0 {
		t.Fatalf("submit_turn effects = %+v, want development's one PENDING after a failed try", submits)
	}
	run.CloseIssue(maintainer, issue)
	run.Step()
	settleForADay(run)

	item = composedWorkItem(t, composed)
	wantCancelled(t, item)
	if submits := effectsOf(item, "submit_turn"); len(submits) != 1 || submits[0].State != repository.EffectSkipped || submits[0].Tries == 0 {
		t.Fatalf("submit_turn effects = %+v, want the tried one SKIPPED by the closure", submits)
	}
	if retained := retainEffects(item); len(retained) != 1 || retained[0].State != repository.EffectDone {
		t.Errorf("retain effects = %+v, want the closure's one DONE: the tried submission may have provisioned the Participant", retained)
	}
	wantNothingBoundToFail(t, item, retention, logged)
	wantStatuses(t, retention, generationScheduled)
}
