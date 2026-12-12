package configurabletarget_test

// V7 fix round 1 on the composed memory target: the Participant retention
// of a closure (integrity gaps G2 and G3, the round-1 nit of a Work Item
// without platform Participants) through a Retention port the test
// controls, and the retirement of an earlier Attempt's clarification rounds
// (the round-1 nit of answers to them while the retirement is pending).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// controlledRetention is a coordinator.Retention that is busy for its first
// busy schedulings and records every call.
type controlledRetention struct {
	mutex     sync.Mutex
	busy      int
	scheduled []string
	cancelled []string
}

func (retention *controlledRetention) ScheduleRetention(_ context.Context, workItem, token string, _ time.Time) error {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	if retention.busy > 0 {
		retention.busy--
		return fmt.Errorf("work item %s: %w", workItem, coordinator.ErrRetentionBusy)
	}
	if !slices.Contains(retention.scheduled, token) {
		retention.scheduled = append(retention.scheduled, token)
	}
	return nil
}

func (retention *controlledRetention) Reactivate(_ context.Context, workItem string) ([]string, error) {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	retention.cancelled = append(retention.cancelled, workItem)
	return nil, nil
}

func (retention *controlledRetention) tokens() []string {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	return slices.Clone(retention.scheduled)
}

func retainedRun(t *testing.T, retention *controlledRetention, definition string) (*scenario.Run, fakegithub.User, int, *composition) {
	t.Helper()
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Retention, config.Core.ParticipantRetention = retention, 7*24*time.Hour
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(definition))
	return run, maintainer, issue, composed
}

func retainEffects(item repository.WorkItem) []repository.Effect {
	var effects []repository.Effect
	for _, effect := range item.Effects {
		if effect.Kind == "retain_participants" {
			effects = append(effects, effect)
		}
	}
	return effects
}

func composedWorkItem(t *testing.T, composed *composition) repository.WorkItem {
	t.Helper()
	item, err := composed.items.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return item
}

// G2: a retention that a Turn keeps busy for longer than the ordinary eight
// tries of an effect is retried for as long as it is busy: it is scheduled
// once it is no longer busy, and its effect never ends FAILED nor causes a
// Human Handoff.
func TestABusyRetentionOutlastsTheEffectTries(t *testing.T) {
	t.Parallel()
	retention := &controlledRetention{busy: 12}
	run, maintainer, issue, composed := retainedRun(t, retention, walkingSkeleton)
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	run.CloseIssue(maintainer, issue)
	run.Step()
	for range 60 {
		run.AdvanceClock(5 * time.Minute)
		run.Step()
	}

	item := composedWorkItem(t, composed)
	retained := retainEffects(item)
	if len(retained) != 1 || retained[0].State != repository.EffectDone || retained[0].Tries <= 8 {
		t.Fatalf("retain effects = %+v, want one DONE after more than eight tries", retained)
	}
	if tokens := retention.tokens(); !slices.Equal(tokens, []string{retained[0].ID}) {
		t.Errorf("scheduled retention tokens = %q, want the effect's %s once", tokens, retained[0].ID)
	}
	if attempt := item.Attempts[0]; attempt.State != repository.AttemptCompleted || attempt.Handoff != nil {
		t.Errorf("Attempt = %+v, want it still COMPLETED without a Handoff", attempt)
	}
}

// G3: closing, reopening, and closing the Issue again without a binding in
// between schedules the retention once: the first closure's retention is
// still live, so the second closure schedules no other.
func TestAClosureAfterAReopenWithoutABindingSchedulesNoSecondRetention(t *testing.T) {
	t.Parallel()
	retention := &controlledRetention{}
	run, maintainer, issue, composed := retainedRun(t, retention, walkingSkeleton)
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	for range 2 {
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)
	}
	run.CloseIssue(maintainer, issue)
	run.Step()
	settle(run)

	if retained := retainEffects(composedWorkItem(t, composed)); len(retained) != 1 {
		t.Errorf("retain effects = %+v, want the first closure's only", retained)
	}
	if tokens := retention.tokens(); len(tokens) != 1 {
		t.Errorf("scheduled retention tokens = %q, want one", tokens)
	}
}

// Round-1 nit: a Work Item whose platform never provisioned a Participant,
// because its first Stage's on_start action failed for good before any Turn
// was submitted, has nothing to retain: its closure schedules no
// retention.
func TestAWorkItemWithoutPlatformParticipantsSchedulesNoRetention(t *testing.T) {
	t.Parallel()
	retention := &controlledRetention{}
	started := strings.Replace(walkingSkeleton, "    profile: developer\n",
		"    profile: developer\n    on_start:\n      - github_label_add: work:started\n", 1)
	run, maintainer, issue, composed := retainedRun(t, retention, started)
	run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:started", Status: http.StatusBadGateway, Times: -1,
	})
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	for range 30 {
		run.AdvanceClock(10 * time.Minute)
		run.Step()
	}
	if item := composedWorkItem(t, composed); item.Attempts[0].State != repository.AttemptHumanHandoff || len(run.Effects().Admissions) != 0 {
		t.Fatalf("Attempt = %+v with admissions %+v, want it handed off before any Turn", item.Attempts[0], run.Effects().Admissions)
	}
	run.CloseIssue(maintainer, issue)
	run.Step()
	settle(run)

	if retained := retainEffects(composedWorkItem(t, composed)); len(retained) != 0 {
		t.Errorf("retain effects = %+v, want none: no Participant was provisioned", retained)
	}
	if tokens := retention.tokens(); len(tokens) != 0 {
		t.Errorf("scheduled retention tokens = %q, want none", tokens)
	}
}

// pendingRetirement is a Collaboration whose Retire fails transiently while
// failing is set.
type pendingRetirement struct {
	repository.Collaboration
	mutex   sync.Mutex
	failing bool
	tries   int
}

func (collaboration *pendingRetirement) Retire(ctx context.Context, workItem string) error {
	collaboration.mutex.Lock()
	collaboration.tries++
	failing := collaboration.failing
	collaboration.mutex.Unlock()
	if failing {
		return errors.New("the collaboration store is unavailable")
	}
	return collaboration.Collaboration.Retire(ctx, workItem)
}

func (collaboration *pendingRetirement) set(failing bool) (tries int) {
	collaboration.mutex.Lock()
	defer collaboration.mutex.Unlock()
	collaboration.failing = failing
	return collaboration.tries
}

// Round-1 nit (Q12, carry-over 6): once a binding after the reopen starts
// the next Attempt, an answer to a round of the earlier Attempt is refused,
// even before the effect that retires those rounds took effect: it is not
// admitted, gets no receipt, and reaches no Turn of the new Attempt.
func TestAnAnswerToAnEarlierAttemptsRoundIsRefusedOnceTheRebindStarts(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	retirement := &pendingRetirement{Collaboration: repositories.Collaboration}
	repositories.Collaboration = retirement
	composed := &composition{repositories: repositories}
	run, maintainer, issue := composedRun(t, composed, workflowFile(clarifyingWorkflow))
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	first := latestRound(t, run)
	run.CloseIssue(maintainer, issue)
	run.Step()
	run.ReopenIssue(maintainer, issue)
	run.Step()
	settle(run)

	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Should the greeting be short?"))
	retirement.set(true)
	run.RemoveLabel(maintainer, issue, bindingLabelX)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if tries := retirement.set(true); tries == 0 {
		t.Fatal("the rebind did not try to retire the earlier rounds: the scenario must exercise the pending retirement")
	}
	if item := composedWorkItem(t, composed); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptActive {
		t.Fatalf("Attempts = %+v, want the new Attempt ACTIVE while the retirement is pending", item.Attempts)
	}
	comments := len(omnigrexCommentBodies(t, run))
	state, err := repositories.Collaboration.Get(t.Context(), composedWorkItem(t, composed).ID)
	if err != nil {
		t.Fatal(err)
	}
	inputs := len(state.Inputs)
	run.Comment(maintainer, issue, "/omnigrex answer "+first+"\nUse English.")
	run.Step()

	state, err = repositories.Collaboration.Get(t.Context(), composedWorkItem(t, composed).ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Inputs) != inputs {
		t.Errorf("collaboration inputs = %+v, want the answer to the earlier Attempt's round %s refused", state.Inputs[inputs:], first)
	}
	if bodies := omnigrexCommentBodies(t, run); len(bodies) != comments {
		t.Errorf("Omnigrex comments = %q, want no receipt for the refused answer", bodies[comments:])
	}

	retirement.set(false)
	for range 6 {
		run.AdvanceClock(5 * time.Minute)
		run.Step()
	}
	if second := latestRound(t, run); second == first {
		t.Errorf("the new Attempt's latest round = %s, want its own question once the retirement took effect", second)
	}
	for _, admission := range run.Effects().Admissions[1:] {
		for _, input := range admission.Inputs {
			if input.Kind != "issue" {
				t.Errorf("the new Attempt's Turn input %+v, want only the Issue", input)
			}
		}
	}
}
