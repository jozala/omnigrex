package configurabletarget_test

// Phase-two slice V5 review fix round 2 on the composed memory target,
// whose coordinator's Turn requests, Work Item repository, and Participant
// retention a test may wrap: E1's Turn submission that fails for good, the
// round-2 nit of a queued request's label and a retried delivery, and
// D7d's resume whose save fails. They are written before the fixes.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// failingSubmissions is a platform whose every Turn submission fails.
type failingSubmissions struct {
	turnexecution.TurnRequests
}

func (failingSubmissions) Submit(context.Context, turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	return turnexecution.TurnAcceptance{}, errors.New("the platform is down")
}

// E1: an activation whose Turn submission the platform never accepted has
// no Turn to stop. development's submit_turn fails for good, which hands
// the Attempt off (EFFECT_FAILED); the activation is not left stopping, so
// omnigrex:run starts Attempt 2.
func TestASubmissionThatFailedForGoodLeavesNoTurnToStop(t *testing.T) {
	t.Parallel()
	composed := &composition{turns: func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		return failingSubmissions{TurnRequests: turns}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	for range 10 {
		run.AdvanceClock(2 * time.Hour)
		run.Step()
	}
	attempt := wantHandoff(t, mustRead(t, composed.items.read), repository.HandoffEffectFailed)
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

// errInjected is the failure an injected repository fault returns.
var errInjected = errors.New("injected repository fault")

// faultyWorkItems fails one repository call once: the first Get after a
// Save for which failGetAfter holds, or the first Save for which failSave
// holds.
type faultyWorkItems struct {
	repository.WorkItems
	failGetAfter func(saved repository.WorkItem) bool
	failSave     func(item repository.WorkItem) bool

	mutex  sync.Mutex
	armed  bool
	failed bool
}

func (items *faultyWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	if !items.failed && items.failSave != nil && items.failSave(item) {
		items.failed = true
		items.mutex.Unlock()
		return repository.WorkItem{}, errInjected
	}
	items.mutex.Unlock()
	saved, err := items.WorkItems.Save(ctx, item)
	if err == nil && items.failGetAfter != nil {
		items.mutex.Lock()
		if !items.failed && !items.armed && items.failGetAfter(saved) {
			items.armed = true
		}
		items.mutex.Unlock()
	}
	return saved, err
}

func (items *faultyWorkItems) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	items.mutex.Lock()
	if items.armed && !items.failed {
		items.failed = true
		items.mutex.Unlock()
		return repository.WorkItem{}, errInjected
	}
	items.mutex.Unlock()
	return items.WorkItems.Get(ctx, id)
}

// stepPastInjected steps the Run outside any Turn, letting the webhook
// processor retry a delivery whose processing failed for the injected
// fault.
func stepPastInjected(ctx context.Context, run *scenario.Run) error {
	for range 4 {
		err := run.StepOthers(ctx)
		if err == nil || !strings.Contains(err.Error(), errInjected.Error()) {
			return err
		}
		run.AdvanceClock(2 * time.Second)
	}
	return run.StepOthers(ctx)
}

// Round-2 nit (D9): a retried delivery of a trigger label whose request is
// still queued does not remove the label early. work:notes queues notes
// while development runs; the read after the save that queued it fails, so
// the webhook processor processes the delivery again. The label stays on
// the Issue while notes is queued, and is consumed when notes starts.
func TestARetriedDeliveryOfAQueuedLabelRequestKeepsTheLabel(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	faulty := &faultyWorkItems{WorkItems: repositories.WorkItems, failGetAfter: func(saved repository.WorkItem) bool {
		return len(saved.Attempts) == 1 && slices.ContainsFunc(saved.Attempts[0].Activations, func(activation repository.Activation) bool {
			return activation.Stage == "notes" && activation.State == repository.ActivationPending
		})
	}}
	repositories.WorkItems = faulty
	composed := &composition{repositories: repositories}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5Triggers))
	var queued []string
	var pending repository.WorkItem
	scriptProposal(run,
		scriptedagent.Hook(func(ctx context.Context) error {
			run.AddLabel(maintainer, issue, notesLabel)
			return stepPastInjected(ctx, run)
		}),
		scriptedagent.Hook(func(ctx context.Context) error {
			item, err := composed.items.read(ctx)
			pending, queued = item, issueLabelsOf(run)
			return err
		}))
	var duringNotes []string
	scriptPublication(run, "Added the release notes.", scriptedagent.Hook(func(context.Context) error {
		duringNotes = issueLabelsOf(run)
		return nil
	}))
	scriptApproval(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)

	if !faulty.failed {
		t.Fatal("the read after notes was queued did not fail, want the delivery retried")
	}
	if notes := activationsOf(pending.Attempts[0], "notes"); len(notes) != 1 || notes[0].State != repository.ActivationPending {
		t.Fatalf("notes activations after the retry = %+v, want one PENDING", notes)
	}
	if !slices.Contains(queued, notesLabel) {
		t.Errorf("Issue labels while notes was queued after the retry = %q, want %s kept until notes starts", queued, notesLabel)
	}
	if slices.Contains(duringNotes, notesLabel) {
		t.Errorf("Issue labels while notes ran = %q, want %s consumed", duringNotes, notesLabel)
	}
}

// recordingRetention is a Participant retention that records its
// cancellations.
type recordingRetention struct {
	mutex       sync.Mutex
	reactivated int
}

func (retention *recordingRetention) Reactivate(context.Context, string) ([]string, error) {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	retention.reactivated++
	return nil, nil
}

func (*recordingRetention) ScheduleRetention(context.Context, string, string, time.Time) error {
	return nil
}

func (retention *recordingRetention) count() int {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	return retention.reactivated
}

// D7d: the Participant retention is cancelled only by the new Attempt that
// commits, never before its save. The save of the resume's Attempt 2 fails
// once: the retention is not cancelled. The retried delivery resumes, and
// Attempt 2's first effect cancels it.
func TestAResumeWhoseSaveFailedLeavesTheRetention(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	faulty := &faultyWorkItems{WorkItems: repositories.WorkItems, failSave: func(item repository.WorkItem) bool { return len(item.Attempts) == 2 }}
	repositories.WorkItems = faulty
	retention := &recordingRetention{}
	composed := &composition{repositories: repositories, configure: func(config *configurabletarget.Composition) { config.Core.Retention = retention }}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5ResumeWorkflow))
	handOffDevelopment(t, run, maintainer, issue, composed.items.read)

	scriptPublication(run, "Wrote the greeting in English.")
	run.AddLabel(maintainer, issue, legacyStartLabel)
	if err := run.StepOthers(t.Context()); err == nil || !strings.Contains(err.Error(), errInjected.Error()) {
		t.Fatalf("Step after omnigrex:run = %v, want the resume's save to fail", err)
	}
	if item := mustRead(t, composed.items.read); len(item.Attempts) != 1 {
		t.Fatalf("Attempts = %s, want no Attempt 2 after the failed save", described(item.Attempts))
	}
	if got := retention.count(); got != 0 {
		t.Errorf("retention cancellations after the failed save = %d, want none: no Attempt committed", got)
	}

	if err := stepPastInjected(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	settle(run)
	if item := mustRead(t, composed.items.read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %s, want the retried resume's Attempt 2 COMPLETED", described(item.Attempts))
	}
	if got := retention.count(); got != 1 {
		t.Errorf("retention cancellations after Attempt 2 = %d, want one", got)
	}
}
