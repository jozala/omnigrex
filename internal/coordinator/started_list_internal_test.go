package coordinator

import (
	"reflect"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/listworkitems"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// M7 slice S2 (M7-Q28): list_work_items reports a Started Work Item's
// latest Attempt as its presentation shows it: a final Attempt by its state,
// with a Human Handoff's cause; an ACTIVE one as waiting for input while
// its active activation waits for an answer, active with the Stage of its
// active activation, or else of its first queued one, or while it is
// completing, and idle otherwise. A Human Handoff shows the Stage that a
// resume restarts, and the time since when the Attempt waits, is in Human
// Handoff, or is idle shows when the coordinator recorded it (M7 slice S9).
func TestLatestAttemptReportsTheStateWithItsActiveStage(t *testing.T) {
	began := time.Date(2026, 12, 21, 10, 0, 0, 123000, time.FixedZone("CET", 3600))
	handed := began.Add(time.Hour)
	stopped := began.Add(2 * time.Hour)
	ended := repository.Activation{ID: "a1", Stage: "implement", State: repository.ActivationEnded}
	attempt := func(state repository.AttemptState, activations ...repository.Activation) repository.WorkItem {
		return repository.WorkItem{Attempts: []repository.Attempt{
			{Number: 1, State: repository.AttemptCompleted, Activations: []repository.Activation{ended}},
			{Number: 2, State: state, Activations: activations},
		}}
	}
	handedOff := attempt(repository.AttemptHumanHandoff, ended)
	handedOff.Attempts[1].Handoff = &repository.Handoff{Cause: repository.HandoffBlocked, Activation: "a1", Interrupted: "a1", Detail: "The agent's summary.", At: handed}
	unrecordedHandoff := attempt(repository.AttemptHumanHandoff, ended)
	unrecordedHandoff.Attempts[1].Handoff = &repository.Handoff{Cause: repository.HandoffLimitExhausted, Activation: "a1", Stage: "review", Detail: "The budget is used up."}
	waiting := attempt(repository.AttemptActive, ended, repository.Activation{ID: "a2", Stage: "review", State: repository.ActivationActive})
	waiting.Waits = []repository.Wait{{Activation: "a1", Continuation: "a1.c", Began: began.Add(-time.Hour)}, {Activation: "a2", Began: began}}
	unrecordedWait := attempt(repository.AttemptActive, repository.Activation{ID: "a2", Stage: "review", State: repository.ActivationActive})
	unrecordedWait.Waits = []repository.Wait{{Activation: "a2"}}
	endedAt := func(activation repository.Activation, at time.Time) repository.Activation {
		activation.Ended = at
		return activation
	}
	idle := attempt(repository.AttemptActive, endedAt(ended, stopped),
		endedAt(repository.Activation{ID: "a2", Stage: "review", State: repository.ActivationEnded, Dropped: repository.DropSuperseded}, began))
	answered := attempt(repository.AttemptActive, repository.Activation{ID: "a2", Stage: "review", State: repository.ActivationActive})
	answered.Waits = []repository.Wait{{Activation: "a2", Continuation: "a2.c"}}
	completing := attempt(repository.AttemptActive, ended)
	completing.Effects = []repository.Effect{{ID: "e1", Attempt: 2, Activation: "a1", Kind: effectCompleteAttempt, State: repository.EffectPending}}
	for name, test := range map[string]struct {
		item repository.WorkItem
		want *listworkitems.Attempt
	}{
		"no Attempt": {repository.WorkItem{}, nil},
		"completed":  {attempt(repository.AttemptCompleted, ended), &listworkitems.Attempt{State: listworkitems.AttemptCompleted}},
		"cancelled":  {attempt(repository.AttemptCancelled, ended), &listworkitems.Attempt{State: listworkitems.AttemptCancelled}},
		"Human Handoff": {handedOff, &listworkitems.Attempt{
			State: listworkitems.AttemptHumanHandoff, HandoffCause: "BLOCKED", ActiveStage: "implement", StateSince: "2026-12-21T10:00:00.000123Z",
		}},
		"Human Handoff without its time": {unrecordedHandoff, &listworkitems.Attempt{State: listworkitems.AttemptHumanHandoff, HandoffCause: "LIMIT_EXHAUSTED", ActiveStage: "review"}},
		"idle":                           {idle, &listworkitems.Attempt{State: listworkitems.AttemptIdle, StateSince: "2026-12-21T11:00:00.000123Z"}},
		"idle without its time":          {attempt(repository.AttemptActive, ended), &listworkitems.Attempt{State: listworkitems.AttemptIdle}},
		"completing":                     {completing, &listworkitems.Attempt{State: listworkitems.AttemptActive}},
		"active": {attempt(repository.AttemptActive, ended,
			repository.Activation{ID: "a2", Stage: "review", State: repository.ActivationActive},
			repository.Activation{ID: "a3", Stage: "fix", State: repository.ActivationPending},
		), &listworkitems.Attempt{State: listworkitems.AttemptActive, ActiveStage: "review"}},
		"queued": {attempt(repository.AttemptActive, ended,
			repository.Activation{ID: "a2", Stage: "review", State: repository.ActivationPending},
			repository.Activation{ID: "a3", Stage: "fix", State: repository.ActivationPending},
		), &listworkitems.Attempt{State: listworkitems.AttemptActive, ActiveStage: "review"}},
		"waiting for input":        {waiting, &listworkitems.Attempt{State: listworkitems.AttemptWaitingForInput, ActiveStage: "review", StateSince: "2026-12-21T09:00:00.000123Z"}},
		"waiting without its time": {unrecordedWait, &listworkitems.Attempt{State: listworkitems.AttemptWaitingForInput, ActiveStage: "review"}},
		"answered":                 {answered, &listworkitems.Attempt{State: listworkitems.AttemptActive, ActiveStage: "review"}},
	} {
		if got := latestAttempt(test.item); !reflect.DeepEqual(got, test.want) {
			t.Errorf("latestAttempt() of %s = %+v, want %+v", name, got, test.want)
		}
	}
}
