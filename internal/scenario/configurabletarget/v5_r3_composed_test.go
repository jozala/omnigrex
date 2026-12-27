package configurabletarget_test

// Phase-two slice V5 review fix round 3 on the composed memory target,
// whose coordinator's Turn requests and Work Item repository a test may wrap
// or drive directly: F1 (a stop overtaking a submission in flight), J2 (a
// stop queued by an effect that fails for good during a live Turn), and J3
// (the guard that stops only a Turn the platform may have accepted). They
// are written before the fixes; the pins hold on the current code and fail
// under the mutation each names.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// v5RestartableDevelopment is one development Stage that /omnigrex develop
// also requests: a request while development runs is refused by its budget
// of 1 and hands the Attempt off.
const v5RestartableDevelopment = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: develop
        description: Runs develop.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// interleavedSubmissions fails the first Turn submission, which the
// webhook processor's delivery tries, and runs meanwhile inside the second,
// the retry that the effect worker claimed, before the platform accepts it.
type interleavedSubmissions struct {
	turnexecution.TurnRequests
	meanwhile func(ctx context.Context)

	mutex sync.Mutex
	tries int
}

func (submissions *interleavedSubmissions) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	submissions.mutex.Lock()
	submissions.tries++
	try := submissions.tries
	submissions.mutex.Unlock()
	switch try {
	case 1:
		return turnexecution.TurnAcceptance{}, errors.New("the platform did not answer")
	case 2:
		submissions.meanwhile(ctx)
	}
	return submissions.TurnRequests.Submit(ctx, request)
}

// developmentOf returns the first development activation of the Work Item.
func developmentOf(t *testing.T, item repository.WorkItem) repository.Activation {
	t.Helper()
	if len(item.Attempts) == 0 {
		t.Fatal("the Work Item has no Attempt")
	}
	development := activationsOf(item.Attempts[0], "development")
	if len(development) == 0 {
		t.Fatalf("Attempt 1 = %s, want a development activation", described(item.Attempts[:1]))
	}
	return development[0]
}

// F1: a stop never overtakes a Turn submission in flight. While the effect
// worker submits development's Turn again, after a first try whose outcome
// it cannot know, /omnigrex develop is refused by
// development's budget and hands the Attempt off, which queues the stop of
// development's Turn; a second effect drain then runs before the platform
// accepts the submission. It finds the stop not claimable, so the activation
// is still stopping and the stop untried; once the submission is accepted,
// the stop stops the Turn, and the stopping ends.
func TestAStopWaitsForTheSubmissionInFlight(t *testing.T) {
	t.Parallel()
	composed := &composition{}
	var during repository.WorkItem
	var meanwhileErr error
	submissions := &interleavedSubmissions{}
	composed.turns = func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		submissions.TurnRequests = turns
		return submissions
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5RestartableDevelopment))
	submissions.meanwhile = func(ctx context.Context) {
		meanwhileErr = func() error {
			if err := run.GitHub().Comment(maintainer, issue, "/omnigrex develop"); err != nil {
				return err
			}
			if err := run.StepOthers(ctx); err != nil {
				return err
			}
			if _, err := composed.coordinator().ProcessEffects(ctx); err != nil {
				return err
			}
			var err error
			during, err = composed.items.read(ctx)
			return err
		}()
	}
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	// A Turn that launches on the ended activation fails its worker step;
	// it is reported below, after what the interleaving left.
	var stepErrs []error
	for range 13 {
		run.AdvanceClock(2 * time.Minute)
		if err := run.StepOthers(t.Context()); err != nil {
			stepErrs = append(stepErrs, err)
		}
	}
	if meanwhileErr != nil {
		t.Fatalf("the interleaving failed: %v", meanwhileErr)
	}

	if len(during.Attempts) != 1 || during.Attempts[0].State != repository.AttemptHumanHandoff {
		t.Fatalf("Attempts during the submission = %s, want Attempt 1 in Human Handoff", described(during.Attempts))
	}
	if development := developmentOf(t, during); !development.Stopping {
		t.Errorf("development during the submission = %+v, want it still stopping: the platform may still accept its Turn", development)
	}
	if stops := effectsOf(during, "stop_turn"); len(stops) != 1 || stops[0].State != repository.EffectPending || stops[0].Tries != 0 {
		t.Errorf("stop_turn effects during the submission = %+v, want one untried: no stop is claimable while its activation's submission is claimed", stops)
	}
	item := mustRead(t, composed.items.read)
	if development := developmentOf(t, item); development.Stopping {
		t.Errorf("development after the submission = %+v, want its stopping ended", development)
	}
	if stops := effectsOf(item, "stop_turn"); len(stops) != 1 || stops[0].State != repository.EffectDone {
		t.Errorf("stop_turn effects after the submission = %+v, want one DONE", stops)
	}
	if len(stepErrs) != 0 {
		t.Errorf("worker failures = %v, want none: the stop cancels the accepted request before its Turn launches", stepErrs)
	}
}

// failingCancels is a platform whose every Turn cancellation fails.
type failingCancels struct {
	turnexecution.TurnRequests
}

func (failingCancels) Cancel(context.Context, string) (turnexecution.TurnCancellation, error) {
	return turnexecution.TurnCancellation{}, errors.New("the platform is down")
}

// failingSubmissionsAndCancels is a platform whose every Turn submission
// and cancellation fails.
type failingSubmissionsAndCancels struct {
	failingCancels
}

func (failingSubmissionsAndCancels) Submit(context.Context, turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	return turnexecution.TurnAcceptance{}, errors.New("the platform is down")
}

// J3 (pin, E1e): a Turn submission that failed for good leaves no Turn to
// stop, even when the platform cannot cancel anything: development's
// submit_turn fails for good, which hands the Attempt off, and every
// cancellation fails. No stop is queued, development is not stopping, and
// omnigrex:run starts Attempt 2. Pins against stopping an activation whose
// submission the platform never accepted.
func TestASubmissionThatFailedForGoodIsNotStoppedWhenCancelsFail(t *testing.T) {
	t.Parallel()
	composed := &composition{turns: func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		return failingSubmissionsAndCancels{failingCancels{TurnRequests: turns}}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	for range 10 {
		run.AdvanceClock(2 * time.Hour)
		run.Step()
	}
	item := mustRead(t, composed.items.read)
	attempt := wantHandoff(t, item, repository.HandoffEffectFailed)
	if stops := effectsOf(item, "stop_turn"); len(stops) != 0 {
		t.Errorf("stop_turn effects = %+v, want none for a submission that FAILED", stops)
	}
	for _, activation := range attempt.Activations {
		if activation.Stopping {
			t.Errorf("activation %+v is stopping, want no stop of a Turn the platform never accepted", activation)
		}
	}

	run.AddLabel(maintainer, issue, legacyStartLabel)
	run.Step()
	if item := mustRead(t, composed.items.read); len(item.Attempts) != 2 {
		t.Errorf("Attempts = %s, want omnigrex:run to start Attempt 2", described(item.Attempts))
	}
}

// onceFailingSubmissions is a platform whose first Turn submission fails,
// with an outcome the coordinator cannot know, and whose every cancellation
// fails.
type onceFailingSubmissions struct {
	failingCancels
	once sync.Once
}

func (submissions *onceFailingSubmissions) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	failed := false
	submissions.once.Do(func() { failed = true })
	if failed {
		return turnexecution.TurnAcceptance{}, errors.New("the platform did not answer")
	}
	return submissions.TurnRequests.Submit(ctx, request)
}

// J3 (pin, E1g): a submission that was tried and is backing off may have
// been accepted by the platform, so a handoff stops its Turn. development's
// first submission fails; while it backs off, /omnigrex develop is refused
// by development's budget and hands the Attempt off. development is
// stopping and its stop is queued, which cannot cancel anything here, so the
// stopping stays. Pins against stopping only a DONE submission.
func TestAHandoffDuringASubmissionsBackoffStopsItsTurn(t *testing.T) {
	t.Parallel()
	composed := &composition{turns: func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		return &onceFailingSubmissions{failingCancels: failingCancels{TurnRequests: turns}}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5RestartableDevelopment))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	submits := effectsOf(mustRead(t, composed.items.read), "submit_turn")
	if len(submits) != 1 || submits[0].State != repository.EffectPending || submits[0].Tries != 1 {
		t.Fatalf("submit_turn effects = %+v, want one PENDING after its failed first try", submits)
	}
	run.Comment(maintainer, issue, "/omnigrex develop")
	run.Step()

	item := mustRead(t, composed.items.read)
	wantHandoff(t, item, repository.HandoffLimitExhausted)
	if development := developmentOf(t, item); !development.Stopping {
		t.Errorf("development = %+v, want it stopping: the platform may have accepted its first submission", development)
	}
	if stops := effectsOf(item, "stop_turn"); len(stops) != 1 {
		t.Errorf("stop_turn effects = %+v, want one", stops)
	}
}

// J2 (pin, E1d): the stop of a Turn that a Human Handoff ends is queued
// after the handoff skipped the effects queued after a FAILED effect, so no
// stop is ever skipped. notes runs; work:polish queues polish, and
// /omnigrex polish supersedes that request, whose label removal then fails
// for good while the notes Turn runs. The handoff commits with notes
// stopping and its stop not SKIPPED, and the stop runs. Pins against
// queueing the stop before the skip.
func TestAStopQueuedByAFailedEffectDuringATurnIsNotSkipped(t *testing.T) {
	t.Parallel()
	const maxTries = 8
	composed := &composition{}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5LabelledPolish))
	var primeErr error
	var handedOff repository.WorkItem
	scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
	intents := supersedingPolish(run, maintainer, issue, -1)
	intents = append(intents,
		scriptedagent.Hook(func(ctx context.Context) error {
			// The removal has used all but one of its tries and is due.
			primeErr = func() error {
				item, err := composed.repositories.WorkItems.Get(ctx, composedItem(t, composed).ID)
				if err != nil {
					return err
				}
				index := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool {
					return effect.Kind == "github_label_remove" && effect.Value == polishLabel && effect.State == repository.EffectPending
				})
				if index < 0 {
					return errors.New("the removal of work:polish is not pending")
				}
				item.Effects[index].Tries, item.Effects[index].NotBefore = maxTries-1, time.Time{}
				if _, err := composed.repositories.WorkItems.Save(ctx, item); err != nil {
					return err
				}
				if err := run.StepOthers(ctx); err != nil {
					return err
				}
				handedOff, err = composed.items.read(ctx)
				return err
			}()
			return nil
		}),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes."))
	run.Script(baseline.Developer, intents...)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)

	if primeErr != nil {
		t.Errorf("the failure of the removal during the notes Turn: %v", primeErr)
	}
	if len(handedOff.Attempts) != 1 || handedOff.Attempts[0].State != repository.AttemptHumanHandoff ||
		handedOff.Attempts[0].Handoff == nil || handedOff.Attempts[0].Handoff.Cause != repository.HandoffEffectFailed {
		t.Fatalf("Attempts after the removal failed for good = %s, want Attempt 1 in Human Handoff for EFFECT_FAILED", described(handedOff.Attempts))
	}
	if notes := activationsOf(handedOff.Attempts[0], "notes"); len(notes) != 1 || !notes[0].Stopping {
		t.Errorf("notes activations at the handoff = %+v, want one stopping", notes)
	}
	if stops := effectsOf(handedOff, "stop_turn"); len(stops) != 1 || stops[0].State == repository.EffectSkipped {
		t.Errorf("stop_turn effects at the handoff = %+v, want one, not SKIPPED", stops)
	}
	if stops := effectsOf(mustRead(t, composed.items.read), "stop_turn"); len(stops) != 1 || stops[0].State != repository.EffectDone {
		t.Errorf("stop_turn effects = %+v, want the stop DONE", stops)
	}
}
