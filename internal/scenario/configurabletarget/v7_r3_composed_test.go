package configurabletarget_test

// Phase-two slice V7 fix round 3 on the composed memory target, whose
// Participant retention a test models as the platform keeps it: a Work
// Item's retention generations, each SCHEDULED, COLLECTING once its
// collection is authorized, COLLECTED, or CANCELLED by a reactivation, and
// the Participants whose retained state the platform collected. As the
// PostgreSQL platform does, it refuses to schedule a generation beside a
// live one, or for a Work Item without a live Participant.
//
// Expected behaviour (decisions P1 and P5 of the round):
//
//   - A closure never skips a release_retention that is claimed or has been
//     tried: it may have taken effect, so it runs to its end, like a
//     claimed Turn submission. Only an untried release, which never took
//     effect, is skipped. Unless only such a skipped release follows the
//     last retention, the closure schedules a new retention, ordered after
//     the release (P1).
//   - A closure schedules a retention only when it can succeed: the Work
//     Item has live Participants and no live retention generation. After a
//     release that failed for good, or once every Participant retired as
//     collected, it schedules nothing bound to fail: no scheduling the
//     platform refuses, no FAILED retain_participants, and no effect logged
//     as failed for good (P5).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// The statuses of a modelled retention generation, as the platform names
// them.
const (
	generationScheduled  = "SCHEDULED"
	generationCollecting = "COLLECTING"
	generationCollected  = "COLLECTED"
	generationCancelled  = "CANCELLED"
)

var (
	// errRetentionConflict is the platform's refusal to schedule a
	// retention generation that cannot be scheduled.
	errRetentionConflict = errors.New("the Participant retention cannot be scheduled")
	// errNoAnswer is a reactivation that got no answer.
	errNoAnswer = errors.New("the platform did not answer")
)

type modelledGeneration struct{ token, status string }

// modelledRetention is a coordinator.Retention that keeps the retention of
// one Work Item's Participants as the platform does. Its knobs change the
// platform's answers: busy schedulings answer ErrRetentionBusy, unanswered
// reactivations fail before they take effect, lost reactivations take
// effect and then lose their answer, and during, if set, runs once inside
// the next reactivation that takes effect, before it answers.
type modelledRetention struct {
	composed *composition

	mutex         sync.Mutex
	generations   []modelledGeneration
	collected     []string
	busy          int
	unanswered    int
	lost          int
	during        func(context.Context)
	refused       []string
	reactivations int
	schedulings   int
}

func (retention *modelledRetention) ScheduleRetention(ctx context.Context, workItem, token string, _ time.Time) error {
	item, err := retention.composed.repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return err
	}
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	retention.schedulings++
	if retention.busy > 0 {
		retention.busy--
		return fmt.Errorf("work item %s: %w", workItem, coordinator.ErrRetentionBusy)
	}
	refuse := func(why string) error {
		retention.refused = append(retention.refused, token+": "+why)
		return fmt.Errorf("work item %s: %w: %s", workItem, errRetentionConflict, why)
	}
	for _, generation := range retention.generations {
		switch {
		case generation.token == token && generation.status == generationCancelled:
			return refuse("the generation was cancelled")
		case generation.token == token:
			return nil
		case generation.status == generationScheduled || generation.status == generationCollecting:
			return refuse("a retention generation is live")
		}
	}
	if !slices.ContainsFunc(item.Participants, func(participant repository.Participant) bool {
		return !slices.Contains(retention.collected, participant.ID)
	}) {
		return refuse("the Work Item has no live Participant")
	}
	retention.generations = append(retention.generations, modelledGeneration{token: token, status: generationScheduled})
	return nil
}

func (retention *modelledRetention) Reactivate(ctx context.Context, workItem string) ([]string, error) {
	retention.mutex.Lock()
	retention.reactivations++
	if retention.unanswered > 0 {
		retention.unanswered--
		retention.mutex.Unlock()
		return nil, fmt.Errorf("work item %s: %w", workItem, errNoAnswer)
	}
	if slices.ContainsFunc(retention.generations, func(generation modelledGeneration) bool { return generation.status == generationCollecting }) {
		retention.mutex.Unlock()
		return nil, fmt.Errorf("work item %s: %w", workItem, errCollecting)
	}
	for index := range retention.generations {
		if retention.generations[index].status == generationScheduled {
			retention.generations[index].status = generationCancelled
		}
	}
	if retention.lost > 0 {
		retention.lost--
		retention.mutex.Unlock()
		return nil, fmt.Errorf("work item %s: %w", workItem, errNoAnswer)
	}
	during := retention.during
	retention.during = nil
	collected := slices.Clone(retention.collected)
	retention.mutex.Unlock()
	if during != nil {
		during(ctx)
	}
	return collected, nil
}

// authorize authorizes the collection of the live generation: from now
// on, until it finishes, a reactivation cannot cancel it.
func (retention *modelledRetention) authorize(t *testing.T) {
	t.Helper()
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	for index := range retention.generations {
		if retention.generations[index].status == generationScheduled {
			retention.generations[index].status = generationCollecting
			return
		}
	}
	t.Fatalf("retention generations = %+v, want a SCHEDULED one to collect", retention.generations)
}

// finish finishes the authorized collection: the platform removed the
// retained state of every Participant of the Work Item.
func (retention *modelledRetention) finish(t *testing.T) {
	t.Helper()
	item := composedWorkItem(t, retention.composed)
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	for index := range retention.generations {
		if retention.generations[index].status == generationCollecting {
			retention.generations[index].status = generationCollected
			for _, participant := range item.Participants {
				if !slices.Contains(retention.collected, participant.ID) {
					retention.collected = append(retention.collected, participant.ID)
				}
			}
			return
		}
	}
	t.Fatalf("retention generations = %+v, want a COLLECTING one to finish", retention.generations)
}

// statuses are the statuses of the generations, in scheduling order.
func (retention *modelledRetention) statuses() []string {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	var statuses []string
	for _, generation := range retention.generations {
		statuses = append(statuses, generation.status)
	}
	return statuses
}

func (retention *modelledRetention) state() (refused []string, reactivations int) {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	return slices.Clone(retention.refused), retention.reactivations
}

// scheduled counts the schedulings the platform was asked for.
func (retention *modelledRetention) scheduled() int {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	return retention.schedulings
}

func (retention *modelledRetention) set(change func(*modelledRetention)) {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	change(retention)
}

// recordedLog records the coordinator's log lines.
type recordedLog struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (log *recordedLog) Write(line []byte) (int, error) {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	return log.buffer.Write(line)
}

// retentionFailures returns the lines that log a retain_participants
// effect failed for good.
func (log *recordedLog) retentionFailures() []string {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	var lines []string
	for line := range strings.Lines(log.buffer.String()) {
		if strings.Contains(line, "failed for good") && strings.Contains(line, "kind=retain_participants") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return lines
}

// modelledRun starts a composed Run of definition whose coordinator has the
// modelledRetention and logs to the recordedLog.
func modelledRun(t *testing.T, definition string) (*scenario.Run, fakegithub.User, int, *composition, *modelledRetention, *recordedLog) {
	t.Helper()
	retention, logged := &modelledRetention{}, &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Retention = retention
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	retention.composed = composed
	run, maintainer, issue := composedRun(t, composed, workflowFile(definition))
	return run, maintainer, issue, composed, retention, logged
}

// completedClosedReopened completes Attempt 1 on Pull Request #2, closes
// the Issue, which schedules the retention of its one Participant, and
// reopens it, and returns that Participant.
func completedClosedReopened(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, composed *composition, retention *modelledRetention) repository.Participant {
	t.Helper()
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	closeAndReopen(run, maintainer, issue)
	if statuses := retention.statuses(); !slices.Equal(statuses, []string{generationScheduled}) {
		t.Fatalf("retention generations = %q, want the closure's one SCHEDULED", statuses)
	}
	item := composedWorkItem(t, composed)
	if !item.Dormant || len(item.Participants) != 1 {
		t.Fatalf("Work Item dormant %t with Participants %+v, want it dormant with its one developer Participant", item.Dormant, item.Participants)
	}
	return item.Participants[0]
}

// rebindNow removes the binding label and adds it again, and lets the
// target process the deliveries without letting any retry come due.
func rebindNow(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.RemoveLabel(maintainer, issue, bindingLabelX)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
}

// wantStatuses checks the statuses of the modelled generations.
func wantStatuses(t *testing.T, retention *modelledRetention, want ...string) {
	t.Helper()
	if got := retention.statuses(); !slices.Equal(got, want) {
		t.Errorf("retention generations = %q, want %q", got, want)
	}
}

// wantNothingBoundToFail checks that the closure scheduled no retention
// that the platform refused, and that no retain_participants effect FAILED
// or was logged as failed for good.
func wantNothingBoundToFail(t *testing.T, item repository.WorkItem, retention *modelledRetention, logged *recordedLog) {
	t.Helper()
	if refused, _ := retention.state(); len(refused) != 0 {
		t.Errorf("refused retention schedulings = %q, want none: a closure schedules a retention only when it can succeed", refused)
	}
	for _, effect := range retainEffects(item) {
		if effect.State == repository.EffectFailed {
			t.Errorf("retain_participants effect %+v FAILED, want none bound to fail", effect)
		}
	}
	if failed := logged.retentionFailures(); len(failed) != 0 {
		t.Errorf("log lines = %q, want no retention failed for good", failed)
	}
}

// P1 (I-1): a release of the retention that has been tried and took
// effect is no release to skip. Attempt 1 completes and the closure
// schedules the retention; after the reopen, the rebind starts Attempt 2,
// whose release cancels the retention on the platform but loses its
// answer, so it backs off. The maintainer closes the Issue again: the
// release runs to its end, DONE, and the closure schedules a new retention
// after it, so the Work Item's Participants are retained again.
func TestAClosureAfterATriedReleaseSchedulesANewRetention(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, composed, retention, _ := modelledRun(t, walkingSkeleton)
	completedClosedReopened(t, run, maintainer, issue, composed, retention)
	retention.set(func(retention *modelledRetention) { retention.lost = 1 })

	rebindNow(run, maintainer, issue)
	if releases := effectsOf(composedWorkItem(t, composed), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries != 1 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING after the try whose answer was lost", releases)
	}
	wantStatuses(t, retention, generationCancelled)
	run.CloseIssue(maintainer, issue)
	run.Step()
	settleForADay(run)

	item := composedWorkItem(t, composed)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectDone {
		t.Errorf("release_retention effects = %+v, want the tried one DONE, not skipped", releases)
	}
	if retained := retainEffects(item); len(retained) != 2 || retained[1].State != repository.EffectDone {
		t.Errorf("retain effects = %+v, want the second closure's DONE beside the first's", retained)
	}
	wantStatuses(t, retention, generationCancelled, generationScheduled)
}

// P1 (I-1): a release of the retention that is claimed when the Issue is
// closed again is no release to skip either. The rebind's release gets no
// answer at its first try; while the effect worker tries it again, it
// cancels the retention, and before it answers, the maintainer closes the
// Issue. The closure leaves the claimed release PENDING; it ends DONE with
// its try, and the closure's new retention is scheduled after it.
func TestAClosureDuringTheReleaseSchedulesANewRetentionAfterIt(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, composed, retention, _ := modelledRun(t, walkingSkeleton)
	completedClosedReopened(t, run, maintainer, issue, composed, retention)
	var during repository.WorkItem
	var meanwhileErr error
	retention.set(func(retention *modelledRetention) {
		retention.unanswered = 1
		retention.during = func(ctx context.Context) {
			meanwhileErr = func() error {
				if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
					return err
				}
				if err := run.StepOthers(ctx); err != nil {
					return err
				}
				var err error
				during, err = composed.items.read(ctx)
				return err
			}()
		}
	})

	rebind(run, maintainer, issue)
	settleForADay(run)
	if meanwhileErr != nil {
		t.Fatalf("the interleaving failed: %v", meanwhileErr)
	}

	if len(during.Attempts) != 2 || during.Attempts[1].State != attemptCancelled {
		t.Fatalf("Attempts during the release = %s, want Attempt 2 CANCELLED by the closure", described(during.Attempts))
	}
	if releases := effectsOf(during, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending {
		t.Errorf("release_retention effects during the release = %+v, want the claimed one PENDING, not skipped", releases)
	}
	item := composedWorkItem(t, composed)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectDone {
		t.Errorf("release_retention effects = %+v, want the claimed one DONE with its try", releases)
	}
	if retained := retainEffects(item); len(retained) != 2 || retained[1].State != repository.EffectDone {
		t.Errorf("retain effects = %+v, want the second closure's DONE beside the first's", retained)
	}
	wantStatuses(t, retention, generationCancelled, generationScheduled)
}

// M14, as P1 keeps it: a closure skips a release that was never tried,
// which never took effect, and schedules no other retention beside the one
// it would have released. The first closure's retention is busy on the
// platform, so its retain_participants effect backs off at the head of the
// Work Item's effects; the rebind's release, queued behind it, is untried
// when the maintainer closes the Issue again. The release is SKIPPED, the
// platform is never asked to reactivate, and once the platform is no
// longer busy, the first closure's retention is the Work Item's one.
func TestAClosureBeforeAnUntriedReleaseSchedulesNoOtherRetention(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, composed, retention, _ := modelledRun(t, walkingSkeleton)
	retention.set(func(retention *modelledRetention) { retention.busy = 1000 })
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	closeAndReopen(run, maintainer, issue)

	rebind(run, maintainer, issue)
	if releases := effectsOf(composedWorkItem(t, composed), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries != 0 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING and untried behind the busy retention", releases)
	}
	run.CloseIssue(maintainer, issue)
	run.Step()
	settle(run)
	retention.set(func(retention *modelledRetention) { retention.busy = 0 })
	settleForADay(run)

	item := composedWorkItem(t, composed)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectSkipped || releases[0].Tries != 0 {
		t.Errorf("release_retention effects = %+v, want the untried one SKIPPED by the closure", releases)
	}
	if retained := retainEffects(item); len(retained) != 1 || retained[0].State != repository.EffectDone {
		t.Errorf("retain effects = %+v, want the first closure's only, DONE", retained)
	}
	wantStatuses(t, retention, generationScheduled)
	if _, reactivations := retention.state(); reactivations != 0 {
		t.Errorf("reactivations = %d, want none: the skipped release never ran", reactivations)
	}
}

// P5 (N-4): after a release of the retention that failed for good, a
// closure schedules no retention bound to fail. The rebind's release meets
// a collection that is authorized for longer than its tries, so Attempt 2
// moves to Human Handoff (EFFECT_FAILED). The maintainer then closes the
// Issue, while the generation is still being collected, or once its
// collection finished and no Participant is live.
func TestAClosureAfterAReleaseThatFailedForGoodSchedulesNothingBoundToFail(t *testing.T) {
	t.Parallel()
	for name, finished := range map[string]bool{"collection in progress": false, "collection finished": true} {
		t.Run(name, func(t *testing.T) {
			run, maintainer, issue, composed, retention, logged := modelledRun(t, walkingSkeleton)
			completedClosedReopened(t, run, maintainer, issue, composed, retention)
			retention.authorize(t)

			rebind(run, maintainer, issue)
			settleForADay(run)
			if item := composedWorkItem(t, composed); len(item.Attempts) != 2 || item.Attempts[1].Handoff == nil || item.Attempts[1].Handoff.Cause != repository.HandoffEffectFailed {
				t.Fatalf("Attempts = %s, want the rebound Attempt 2 in Human Handoff for EFFECT_FAILED", described(item.Attempts))
			}
			want := generationCollecting
			if finished {
				retention.finish(t)
				want = generationCollected
			}
			run.CloseIssue(maintainer, issue)
			run.Step()
			settleForADay(run)

			item := composedWorkItem(t, composed)
			if !item.Closed {
				t.Fatalf("Work Item = %+v, want it closed", item)
			}
			wantNothingBoundToFail(t, item, retention, logged)
			wantStatuses(t, retention, want)
		})
	}
}

// P1 and P5: a release tried during an authorized collection runs to its
// end after the closure, and the closure then schedules nothing bound to
// fail. The rebind's release backs off while the platform collects the
// Work Item's Participant; the maintainer closes the Issue, and the
// collection finishes. The release is DONE and retires the collected
// Participant, so the Work Item has no live Participant to retain: no
// scheduling is refused, and nothing fails.
func TestAClosureAfterAReleaseThatRetiredEveryParticipantSchedulesNothingBoundToFail(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, composed, retention, logged := modelledRun(t, walkingSkeleton)
	collected := completedClosedReopened(t, run, maintainer, issue, composed, retention)
	retention.authorize(t)

	rebindNow(run, maintainer, issue)
	if releases := effectsOf(composedWorkItem(t, composed), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries == 0 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING after a try during the collection", releases)
	}
	run.CloseIssue(maintainer, issue)
	run.Step()
	settle(run)
	retention.finish(t)
	settleForADay(run)

	item := composedWorkItem(t, composed)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectDone {
		t.Errorf("release_retention effects = %+v, want the tried one DONE once the collection finished", releases)
	}
	if retired := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == collected.ID }); retired < 0 || !item.Participants[retired].Retired {
		t.Errorf("Participants = %+v, want the collected %s retired by the release", item.Participants, collected.ID)
	}
	wantNothingBoundToFail(t, item, retention, logged)
	wantStatuses(t, retention, generationCollected)
}

// P1 and P5: a release tried during an authorized collection that then
// fails for good after the closure leaves the retention it could not
// release live, so the closure schedules nothing bound to fail beside it.
// The rebind's release backs off while the platform collects the Work
// Item's Participant, and the maintainer closes the Issue; the collection
// outlasts the release's tries. The release runs to its end, FAILED, which
// hands nothing off in the cancelled Attempt, and the collecting
// generation is the Work Item's only one.
func TestAClosureDuringAReleaseThatThenFailsForGoodSchedulesNothingBoundToFail(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, composed, retention, logged := modelledRun(t, walkingSkeleton)
	completedClosedReopened(t, run, maintainer, issue, composed, retention)
	retention.authorize(t)

	rebindNow(run, maintainer, issue)
	if releases := effectsOf(composedWorkItem(t, composed), "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectPending || releases[0].Tries == 0 {
		t.Fatalf("release_retention effects = %+v, want the rebind's one PENDING after a try during the collection", releases)
	}
	run.CloseIssue(maintainer, issue)
	run.Step()
	settleForADay(run)

	item := composedWorkItem(t, composed)
	wantCancelled(t, item)
	if releases := effectsOf(item, "release_retention"); len(releases) != 1 || releases[0].State != repository.EffectFailed {
		t.Errorf("release_retention effects = %+v, want the tried one run to its end, FAILED", releases)
	}
	wantNothingBoundToFail(t, item, retention, logged)
	wantStatuses(t, retention, generationCollecting)
}
