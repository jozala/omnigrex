package configurabletarget_test

// Phase-two slice V7 fix round 2 on the composed memory target, whose
// coordinator's Turn requests, Participant retention, and configuration a
// test may wrap: the Issue close's stop of a Turn whose submission is in
// flight or was never accepted (M4), the rebind after the reopen through
// V5's reactivation of a collected Work Item (I1, M1), a closure again
// before the rebind's release of the retention ran (M14), a retry's Handoff
// input (M3), and a revision-less Turn's frozen head (I2, M2). They are
// written before the reconciliation; a pin holds on the merged code and
// fails under the mutation its report names.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// errCollecting is the platform's answer while the collection of a Work
// Item's retained Participants is in progress: a cancellation to retry.
var errCollecting = errors.New("the collection of the retained Participants is in progress")

// platformRetention is a coordinator.Retention that records every
// scheduling and reactivation, answers errCollecting to the first
// collecting reactivations, and then reports every Participant of the Work
// Item collected once collected is set, as the platform does after its
// collector removed their retained state.
type platformRetention struct {
	composed *composition

	mutex       sync.Mutex
	scheduled   []string
	collecting  int
	collected   bool
	reactivated int
}

func (retention *platformRetention) ScheduleRetention(_ context.Context, _, token string, _ time.Time) error {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	if !slices.Contains(retention.scheduled, token) {
		retention.scheduled = append(retention.scheduled, token)
	}
	return nil
}

func (retention *platformRetention) Reactivate(ctx context.Context, workItem string) ([]string, error) {
	retention.mutex.Lock()
	retention.reactivated++
	if retention.collecting > 0 {
		retention.collecting--
		retention.mutex.Unlock()
		return nil, fmt.Errorf("work item %s: %w", workItem, errCollecting)
	}
	collected := retention.collected
	retention.mutex.Unlock()
	if !collected {
		return nil, nil
	}
	item, err := retention.composed.repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, participant := range item.Participants {
		ids = append(ids, participant.ID)
	}
	return ids, nil
}

// set changes the platform's answers.
func (retention *platformRetention) set(collecting int, collected bool) {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	retention.collecting, retention.collected = collecting, collected
}

func (retention *platformRetention) state() (scheduled []string, reactivated int) {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	return slices.Clone(retention.scheduled), retention.reactivated
}

// platformRun starts a composed Run of definition whose coordinator has the
// platformRetention and configure's changes.
func platformRun(t *testing.T, definition string, configure func(*coordinator.Config)) (*scenario.Run, fakegithub.User, int, *composition, *platformRetention) {
	t.Helper()
	retention := &platformRetention{}
	composed := &composition{}
	retention.composed = composed
	composed.configure = func(config *coordinator.Config) {
		config.Retention = retention
		if configure != nil {
			configure(config)
		}
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(definition))
	return run, maintainer, issue, composed, retention
}

// completeThenReopen completes Attempt 1 on Pull Request #2, closes the
// Issue, which schedules the retention of its Participants, and reopens it.
func completeThenReopen(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, composed *composition, retention *platformRetention) repository.WorkItem {
	t.Helper()
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	closeAndReopen(run, maintainer, issue)
	if scheduled, _ := retention.state(); len(scheduled) != 1 {
		t.Fatalf("scheduled retention tokens = %q, want the closure's one", scheduled)
	}
	item := composedWorkItem(t, composed)
	if !item.Dormant || item.Attempts[0].State != repository.AttemptCompleted {
		t.Fatalf("Work Item dormant %t with Attempts %s, want it dormant after the COMPLETED Attempt 1", item.Dormant, described(item.Attempts))
	}
	return item
}

// wantNewIdentity checks that activation runs a new developer Participant
// identity with a fresh Agent Session, not the retired collected one.
func wantNewIdentity(t *testing.T, item repository.WorkItem, activation repository.Activation, collected repository.Participant) {
	t.Helper()
	if activation.Participant == collected.ID {
		t.Errorf("activation %+v runs the collected Participant %s, want a new identity", activation, collected.ID)
	}
	retired := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == collected.ID })
	if retired < 0 || !item.Participants[retired].Retired {
		t.Errorf("Participants = %+v, want the collected %s Retired", item.Participants, collected.ID)
	}
	fresh := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == activation.Participant })
	if fresh < 0 {
		t.Fatalf("Participants = %+v, want the activation's Participant %s", item.Participants, activation.Participant)
	}
	if participant := item.Participants[fresh]; participant.Retired || participant.Profile != baseline.Developer || participant.SessionID == collected.SessionID {
		t.Errorf("Participant %+v, want a live developer Participant with a fresh Agent Session, not %s", participant, collected.SessionID)
	}
}

// I1 / M1: a rebind after the reopen of a Work Item whose Participants the
// platform collected goes through V5's reactivation: the collected
// Participant retires, and Attempt 2 runs development on a new identity
// with a fresh Agent Session and completes.
func TestARebindAfterTheCollectionRunsANewParticipantIdentity(t *testing.T) {
	run, maintainer, issue, composed, retention := platformRun(t, walkingSkeleton, nil)
	collected := completeThenReopen(t, run, maintainer, issue, composed, retention).Participants[0]
	retention.set(0, true)

	scriptPublication(run, "Published the greeting again.")
	rebind(run, maintainer, issue)

	item := composedWorkItem(t, composed)
	wantRebound(t, item)
	wantNewIdentity(t, item, item.Attempts[1].Activations[0], collected)
}

// I1 / M1: a collection in progress when the rebind starts Attempt 2 is
// retried: the release of the retention backs off while the platform
// answers that it is collecting, and once the collection finished the
// collected Participant retires and Attempt 2 completes on a new identity,
// with no Human Handoff.
func TestARebindDuringTheCollectionRetriesUntilItFinished(t *testing.T) {
	run, maintainer, issue, composed, retention := platformRun(t, walkingSkeleton, nil)
	collected := completeThenReopen(t, run, maintainer, issue, composed, retention).Participants[0]
	retention.set(3, true)

	scriptPublication(run, "Published the greeting again.")
	rebind(run, maintainer, issue)
	for range 20 {
		run.AdvanceClock(5 * time.Minute)
		run.Step()
	}

	item := composedWorkItem(t, composed)
	wantRebound(t, item)
	wantNewIdentity(t, item, item.Attempts[1].Activations[0], collected)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectDone || releases[0].Tries != 4 {
		t.Errorf("release_retention effects = %+v, want one DONE at its fourth try, after the three answers that the platform is collecting", releases)
	}
}

// I1 / M1: a release of the retention that fails for good is no dead end.
// The platform answers that it is collecting for longer than an effect's
// tries, so the rebound Attempt 2 moves to Human Handoff (EFFECT_FAILED);
// once the collection finished, omnigrex:run resumes development in
// Attempt 3 on a new Participant identity, which completes.
func TestAReleaseThatFailedForGoodIsResumedOnceTheCollectionFinished(t *testing.T) {
	run, maintainer, issue, composed, retention := platformRun(t, walkingSkeleton, nil)
	collected := completeThenReopen(t, run, maintainer, issue, composed, retention).Participants[0]
	retention.set(1000, true)

	scriptPublication(run, "Published the greeting again.")
	rebind(run, maintainer, issue)
	for range 30 {
		run.AdvanceClock(10 * time.Minute)
		run.Step()
	}
	if item := composedWorkItem(t, composed); len(item.Attempts) != 2 || item.Attempts[1].Handoff == nil || item.Attempts[1].Handoff.Cause != repository.HandoffEffectFailed {
		t.Fatalf("Attempts = %s, want the rebound Attempt 2 in Human Handoff for EFFECT_FAILED", described(item.Attempts))
	}

	retention.set(0, true)
	run.AddLabel(maintainer, issue, legacyStartLabel)
	run.Step()
	settle(run)

	item := composedWorkItem(t, composed)
	if len(item.Attempts) != 3 || item.Attempts[2].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %s, want omnigrex:run to resume development in Attempt 3, COMPLETED", described(item.Attempts))
	}
	wantNewIdentity(t, item, item.Attempts[2].Activations[0], collected)
}

// M14: closing the Issue again before the rebind's release of the
// retention took effect neither releases nor schedules another retention.
// Attempt 1 completes and the closure schedules the retention; after the
// reopen, the rebind starts Attempt 2, whose release backs off while the
// platform answers that it is collecting. The maintainer closes the Issue
// again: the closure cancels Attempt 2 and skips its release, which never
// runs again, and the first closure's retention, which nothing released,
// is still the Work Item's one. Pinned outcome: one retain_participants
// effect, one scheduled retention token, no reactivation after the one the
// rebind tried, and no Participant retired.
func TestAClosureBeforeTheRebindsReleaseSchedulesNoOtherRetention(t *testing.T) {
	run, maintainer, issue, composed, retention := platformRun(t, walkingSkeleton, nil)
	completeThenReopen(t, run, maintainer, issue, composed, retention)
	retention.set(1000, false)

	scriptPublication(run, "Published the greeting again.")
	rebind(run, maintainer, issue)
	if releases := effectsOf(composedWorkItem(t, composed), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING while the platform is collecting", releases)
	}
	_, tried := retention.state()
	run.CloseIssue(maintainer, issue)
	run.Step()
	settleForADay(run)

	item := composedWorkItem(t, composed)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectSkipped {
		t.Errorf("release_retention effects = %+v, want the rebind's one SKIPPED by the closure", releases)
	}
	if retained := retainEffects(item); len(retained) != 1 {
		t.Errorf("retain effects = %+v, want the first closure's only: its retention was never released", retained)
	}
	scheduled, reactivated := retention.state()
	if len(scheduled) != 1 {
		t.Errorf("scheduled retention tokens = %q, want the first closure's one", scheduled)
	}
	if reactivated != tried {
		t.Errorf("reactivations = %d, want none after the closure skipped the release (%d before)", reactivated, tried)
	}
	for _, participant := range item.Participants {
		if participant.Retired {
			t.Errorf("Participant %+v is retired, want the first closure's retained Participants as they were", participant)
		}
	}
}

// M3: a retry of the first Turn of a resumed activation on a new
// Participant identity receives the Human Handoff record too, as the Turn
// it retries did. Development opens the Change Proposal and ends without an
// outcome; the platform collected its Participants, so omnigrex:run resumes
// development on a new identity, whose Turn crashes and is retried.
func TestARetryOfAResumedTurnKeepsItsHandoffInput(t *testing.T) {
	run, maintainer, issue, composed, retention := platformRun(t, v5ResumeWorkflow, func(config *coordinator.Config) {
		config.InfrastructureRetryLimit = 1
	})
	handOffDevelopment(t, run, maintainer, issue, composed.items.read)
	retention.set(0, true)

	run.Script(baseline.Developer, scriptedagent.Crash())
	scriptPublication(run, "Wrote the greeting in English.")
	run.AddLabel(maintainer, issue, legacyStartLabel)
	run.Step()
	settleForADay(run)

	item := composedWorkItem(t, composed)
	if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %s, want the resumed Attempt 2 COMPLETED by the retry", described(item.Attempts))
	}
	admissions := run.Effects().Admissions
	if len(admissions) != 3 {
		t.Fatalf("admissions = %+v, want the interrupted Turn, the resumed one, and its retry", admissions)
	}
	for index, admission := range admissions[1:] {
		if !slices.ContainsFunc(admission.Inputs, func(input scenario.Input) bool { return input.Kind == scenario.InputHandoff }) {
			t.Errorf("admission %d of Attempt 2 = %+v, want the Human Handoff record of Attempt 1", index+1, admission)
		}
	}
}

// recordedSubmissions records every Turn submission's request, and fails
// the first submission of stage before the platform receives it, with an
// outcome the coordinator cannot know.
type recordedSubmissions struct {
	turnexecution.TurnRequests
	stage string

	mutex     sync.Mutex
	failed    bool
	submitted []turnexecution.TurnRequest
}

func (submissions *recordedSubmissions) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	submissions.mutex.Lock()
	submissions.submitted = append(submissions.submitted, request)
	fail := false
	if turn, err := coordinator.DecodeTurn(request.Intent); err == nil && turn.Stage == submissions.stage && !submissions.failed {
		submissions.failed, fail = true, true
	}
	submissions.mutex.Unlock()
	if fail {
		return turnexecution.TurnAcceptance{}, errors.New("the platform did not answer")
	}
	return submissions.TurnRequests.Submit(ctx, request)
}

func (submissions *recordedSubmissions) of(t *testing.T, stage string) []turnexecution.TurnRequest {
	t.Helper()
	submissions.mutex.Lock()
	defer submissions.mutex.Unlock()
	var found []turnexecution.TurnRequest
	for _, request := range submissions.submitted {
		if turn, err := coordinator.DecodeTurn(request.Intent); err == nil && turn.Stage == stage {
			found = append(found, request)
		}
	}
	return found
}

// I2 / M2 (V5 r1 D6): a revision-less Turn works on the head its request
// froze at its first submission, so every submission of the request is the
// same request, which the platform accepts idempotently. /omnigrex notes
// queues notes while development opens Pull Request #2; notes' request
// carries no revision. Its first submission gets no answer; a maintainer
// pushes to omnigrex/issue-1 before the effect worker submits it again. The
// two submissions carry the same intent, whose Change Proposal is #2 at the
// head before the push, and notes runs once.
func TestARevisionLessTurnKeepsTheHeadItsRequestFroze(t *testing.T) {
	submissions := &recordedSubmissions{stage: "notes"}
	composed := &composition{turns: func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		submissions.TurnRequests = turns
		return submissions
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5Triggers))
	scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The release notes need the maintainer's wording."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	frozen := pullRequestHead(run)
	if notes := submissions.of(t, "notes"); len(notes) != 1 {
		t.Fatalf("notes submissions = %d, want its first, which got no answer", len(notes))
	}
	pushed := humanPush(run, maintainer, "human.txt")
	for range 6 {
		run.AdvanceClock(2 * time.Minute)
		run.Step()
	}

	notes := submissions.of(t, "notes")
	if len(notes) < 2 {
		t.Fatalf("notes submissions = %d, want the first and its retry", len(notes))
	}
	for index, request := range notes {
		if !json.Valid(request.Intent) || string(request.Intent) != string(notes[0].Intent) || request.ID != notes[0].ID {
			t.Errorf("notes submission %d = %s %s, want the first's request %s %s", index, request.ID, request.Intent, notes[0].ID, notes[0].Intent)
		}
	}
	turn, err := coordinator.DecodeTurn(notes[len(notes)-1].Intent)
	if err != nil {
		t.Fatal(err)
	}
	if turn.ChangeProposal == nil || turn.ChangeProposal.Number != pullRequest || turn.ChangeProposal.Head != frozen || frozen == pushed {
		t.Errorf("notes' Change Proposal = %+v, want #%d at the head %s it froze before the push to %s", turn.ChangeProposal, pullRequest, frozen, pushed)
	}
	if stages := admittedStages(run); countLines(stages, "notes") != 1 {
		t.Errorf("admitted Stages = %q, want notes once", stages)
	}
}

// M4: an Issue close never skips a Turn submission in flight, and stops
// the Turn once the submission's try ended. While the effect worker
// submits development's Turn again, after a first try whose outcome it
// cannot know, the maintainer closes the Issue and a second effect drain
// runs before the platform accepts the submission. The Attempt is
// CANCELLED, development is stopping, the submission is still PENDING, and
// the stop untried; once the platform accepted the submission, the
// submission is DONE, the stop cancels the accepted Turn request, and the
// stopping ends. No Turn declares an outcome.
func TestAClosureWaitsForTheSubmissionInFlightThenStopsItsTurn(t *testing.T) {
	composed := &composition{}
	var during repository.WorkItem
	var meanwhileErr error
	submissions := &interleavedSubmissions{}
	composed.turns = func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		submissions.TurnRequests = turns
		return submissions
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(walkingSkeleton))
	submissions.meanwhile = func(ctx context.Context) {
		meanwhileErr = func() error {
			if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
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
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."), scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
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

	if len(during.Attempts) != 1 || during.Attempts[0].State != attemptCancelled {
		t.Fatalf("Attempts during the submission = %s, want Attempt 1 CANCELLED", described(during.Attempts))
	}
	if development := developmentOf(t, during); !development.Stopping {
		t.Errorf("development during the submission = %+v, want it stopping: the platform may still accept its Turn", development)
	}
	if submits := effectsOf(during, "submit_turn"); len(submits) != 1 || submits[0].State != repository.EffectPending {
		t.Errorf("submit_turn effects during the submission = %+v, want the one in flight PENDING, not skipped", submits)
	}
	if stops := effectsOf(during, "stop_turn"); len(stops) != 1 || stops[0].State != repository.EffectPending || stops[0].Tries != 0 {
		t.Errorf("stop_turn effects during the submission = %+v, want one untried while the submission is claimed", stops)
	}
	item := mustRead(t, composed.items.read)
	if development := developmentOf(t, item); development.Stopping {
		t.Errorf("development after the submission = %+v, want its stopping ended", development)
	}
	if submits := effectsOf(item, "submit_turn"); len(submits) != 1 || submits[0].State != repository.EffectDone {
		t.Errorf("submit_turn effects after the submission = %+v, want the accepted one DONE", submits)
	}
	if stops := effectsOf(item, "stop_turn"); len(stops) != 1 || stops[0].State != repository.EffectDone {
		t.Errorf("stop_turn effects after the submission = %+v, want one DONE", stops)
	}
	wantNoSucceededDeclaration(t, run)
	if len(stepErrs) != 0 {
		t.Errorf("worker failures = %v, want none: the stop cancels the accepted request before its Turn launches", stepErrs)
	}
}

// M4: an Issue close before the platform accepted the Turn leaves no Turn
// to stop. development's first submission never reaches the platform; while
// it backs off, the maintainer closes the Issue. The stop finds no request
// on the platform, so development's stopping ends; after the reopen, the
// rebind starts Attempt 2, which completes, and nothing says that a stopped
// Turn is still finishing.
func TestAClosureBeforeThePlatformAcceptedTheTurnEndsTheStopping(t *testing.T) {
	composed := &composition{turns: func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		return &unansweredSubmissions{TurnRequests: turns}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(walkingSkeleton))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if submits := effectsOf(mustRead(t, composed.items.read), "submit_turn"); len(submits) != 1 || submits[0].State != repository.EffectPending || submits[0].Tries != 1 {
		t.Fatalf("submit_turn effects = %+v, want one PENDING after its failed first try", submits)
	}
	run.CloseIssue(maintainer, issue)
	run.Step()
	settle(run)

	item := mustRead(t, composed.items.read)
	wantCancelled(t, item)
	if development := developmentOf(t, item); development.Stopping {
		t.Errorf("development = %+v, want its stopping ended: the platform knows no Turn of it", development)
	}
	if stops := effectsOf(item, "stop_turn"); len(stops) != 1 || stops[0].State != repository.EffectDone {
		t.Errorf("stop_turn effects = %+v, want one DONE", stops)
	}

	run.ReopenIssue(maintainer, issue)
	run.Step()
	settle(run)
	scriptProposal(run)
	rebind(run, maintainer, issue)
	wantRebound(t, mustRead(t, composed.items.read))
	if finishing := developerComments(t, run, "still finishing"); len(finishing) != 0 {
		t.Errorf("Developer App comments = %q, want none that says a stopped Turn is still finishing", finishing)
	}
}
