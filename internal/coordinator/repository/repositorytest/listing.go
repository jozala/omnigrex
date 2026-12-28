package repositorytest

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runListing checks the list of Work Items of the overview (UI-Q23), and the
// start of an Attempt, which it tells.
func runListing(t *testing.T, binding Binding) {
	started := time.Date(2026, 12, 24, 9, 30, 15, 123456000, time.UTC)
	active := repository.Standing(repository.AttemptActive)
	list := func(t *testing.T, repositories repository.Repositories, filter repository.ListFilter) []repository.ListedWorkItem {
		t.Helper()
		listed, err := repositories.WorkItems.List(t.Context(), filter)
		if err != nil {
			t.Fatalf("List(%+v) error = %v", filter, err)
		}
		return listed
	}
	// one is the only Work Item that stands as standing.
	one := func(t *testing.T, repositories repository.Repositories, standing repository.Standing) repository.ListedWorkItem {
		t.Helper()
		listed := list(t, repositories, repository.ListFilter{Standing: standing})
		if len(listed) != 1 {
			t.Fatalf("List() of %s = %+v, want one Work Item", standing, listed)
		}
		return listed[0]
	}

	t.Run("AnAttemptKeepsWhenItStarted", func(t *testing.T) {
		repositories := binding.Open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		item.Attempts[0].Started = started
		item = saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil || !got.Attempts[0].Started.Equal(started) {
			t.Fatalf("Get() = (started %s, %v), want %s", got.Attempts[0].Started, err, started)
		}
		if listed := one(t, repositories, active); !listed.Started.Equal(started) {
			t.Errorf("List() tells the start %s, want %s", listed.Started, started)
		}
		for name, changed := range map[string]time.Time{"another start": started.Add(time.Second), "no start": {}} {
			next := got.Clone()
			next.Attempts[0].Started = changed
			if _, err := repositories.WorkItems.Save(t.Context(), next); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Save() with %s error = %v, want ErrInvalid", name, err)
			}
		}
	})

	t.Run("ListLeavesWhatTheFilterNames", func(t *testing.T) {
		repositories := binding.Open(t)
		create(t, repositories, "work-item-1")
		activeAttempt(repositories, t, create(t, repositories, "work-item-2"))
		completedAttempt(repositories, t, create(t, repositories, "work-item-3"))
		handedOffAttempt(repositories, t, create(t, repositories, "work-item-4"))
		closed := closedWorkItem(repositories, t, create(t, repositories, "work-item-5"))
		dormantWorkItem(repositories, t, create(t, repositories, "work-item-6"))
		wrote := omnigrexEntry("wrote")
		wrote.Author = repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann", ExternalID: "7"}
		if _, err := repositories.Conversation.Record(t.Context(), closed.ID, wrote); err != nil {
			t.Fatal(err)
		}
		other := newWorkItem("work-item-7", "y")
		other.Repository = repository.CodeRepository{ID: 9124, Owner: "acme", Name: "gadgets"}
		other.Texts[0].Author = wrote.Author
		if _, err := repositories.WorkItems.Create(t.Context(), other); err != nil {
			t.Fatal(err)
		}
		unbound := newWorkItem("work-item-8", "")
		if _, err := repositories.WorkItems.Create(t.Context(), unbound); err != nil {
			t.Fatal(err)
		}
		notStarted, here := repository.StandingNotStarted, widgets.Owner+"/"+widgets.Name
		for _, tc := range []struct {
			filter repository.ListFilter
			want   []int64
		}{
			{repository.ListFilter{}, []int64{8, 7, 6, 5, 4, 3, 2, 1}},
			{repository.ListFilter{Standing: notStarted}, []int64{8, 7, 1}},
			{repository.ListFilter{Standing: active}, []int64{2}},
			{repository.ListFilter{Standing: repository.Standing(repository.AttemptCompleted)}, []int64{3}},
			{repository.ListFilter{Standing: repository.Standing(repository.AttemptHumanHandoff)}, []int64{4}},
			{repository.ListFilter{Standing: repository.Standing(repository.AttemptCancelled)}, nil},
			{repository.ListFilter{Standing: repository.StandingClosed}, []int64{5}},
			{repository.ListFilter{Standing: repository.StandingDormant}, []int64{6}},
			{repository.ListFilter{Standing: notStarted, Repository: here}, []int64{8, 1}},
			{repository.ListFilter{Standing: notStarted, Repository: "acme/gadgets"}, []int64{7}},
			{repository.ListFilter{Standing: notStarted, Repository: "gadgets"}, nil},
			{repository.ListFilter{Standing: notStarted, Workflow: "x"}, []int64{1}},
			{repository.ListFilter{Standing: notStarted, Repository: here, Workflow: "y"}, nil},
			{repository.ListFilter{Involving: wrote.Author.ExternalID}, []int64{7, 5}},
		} {
			var numbers []int64
			for _, item := range list(t, repositories, tc.filter) {
				numbers = append(numbers, item.Number)
			}
			if !reflect.DeepEqual(numbers, tc.want) {
				t.Errorf("List(%+v) = %v, want %v", tc.filter, numbers, tc.want)
			}
		}
	})

	t.Run("ListTellsWhatGoesOn", func(t *testing.T) {
		for name, tc := range map[string]struct {
			start func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
			want  repository.ListedWorkItem
		}{
			"an active Stage": {activeAttempt, repository.ListedWorkItem{ActiveStage: "development", TurnRequest: "turn-request-1"}},
			"an open wait":    {waiting, repository.ListedWorkItem{ActiveStage: "development", WaitsForInput: true, TurnRequest: "turn-request-1"}},
			"an answered wait": {func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
				return saved(t, repositories, continuation(waiting(repositories, t, item)))
			}, repository.ListedWorkItem{ActiveStage: "development", TurnRequest: "turn-request-1.1"}},
			"an active Stage and a queued one": {withEventsAndEffects, repository.ListedWorkItem{ActiveStage: "development", TurnRequest: "turn-request-1"}},
			"a queued Stage": {func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
				item = withEventsAndEffects(repositories, t, item)
				item.Attempts[0].Activations[0].State = repository.ActivationEnded
				declare(&item.Attempts[0].Activations[0])
				return saved(t, repositories, item)
			}, repository.ListedWorkItem{ActiveStage: "review"}},
			"two queued Stages": {func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
				item = withEventsAndEffects(repositories, t, item)
				item.Attempts[0].Activations[0].State = repository.ActivationEnded
				declare(&item.Attempts[0].Activations[0])
				later := item.Attempts[0].Activations[1]
				later.ID, later.TurnRequestID, later.Stage = "activation-0", "turn-request-0", "audit"
				item.Attempts[0].Activations = append(item.Attempts[0].Activations, later)
				return saved(t, repositories, item)
			}, repository.ListedWorkItem{ActiveStage: "review"}},
			"nothing": {endedActivation, repository.ListedWorkItem{}},
			"the end of the Attempt": {func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
				item = endedActivation(repositories, t, item)
				item.Effects = append(item.Effects, effect("effect-1", repository.EffectKindCompleteAttempt, "", repository.EffectPending))
				return saved(t, repositories, item)
			}, repository.ListedWorkItem{Completing: true}},
			"running checks": {checksActivation, repository.ListedWorkItem{ActiveStage: "ci", EvaluatedIn: testDefinition.Hash}},
			"queued checks": {func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
				item = withChecksActivation(withAttempt(repositories, t, item, repository.AttemptActive))
				queued := &item.Attempts[0].Activations[1]
				queued.State, queued.Checks.ClaimedUntil = repository.ActivationPending, time.Time{}
				return saved(t, repositories, item)
			}, repository.ListedWorkItem{ActiveStage: "ci"}},
			"ended checks": {endedUnrecordedActivation, repository.ListedWorkItem{}},
		} {
			t.Run(name, func(t *testing.T) {
				repositories := binding.Open(t)
				item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
				tc.want.ID, tc.want.Number, tc.want.Repository, tc.want.Title, tc.want.Workflow = item.ID, item.Number, item.Repository, item.Texts[0].Title, item.Workflow
				if got := one(t, repositories, active); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("List() = %+v, want %+v", got, tc.want)
				}
			})
		}
	})

	t.Run("ListTellsWhenTheActiveStageStarted", func(t *testing.T) {
		repositories := binding.Open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		item.Attempts[0].Started, item.Attempts[0].Activations[0].Started = started, started.Add(time.Minute)
		item = saved(t, repositories, item)
		if got := one(t, repositories, active); !got.StageStarted.Equal(started.Add(time.Minute)) {
			t.Errorf("List() tells the start %s of the Stage, want %s", got.StageStarted, started.Add(time.Minute))
		}
		item.Attempts[0].Activations[0].State = repository.ActivationEnded
		declare(&item.Attempts[0].Activations[0])
		saved(t, repositories, item)
		if got := one(t, repositories, active); !got.StageStarted.IsZero() {
			t.Errorf("List() tells the start %s of a Stage, want none once it ended", got.StageStarted)
		}
	})

	// The checks of the first Attempt failed, and those of the second passed
	// before a merge that conflicted.
	t.Run("ListTellsTheLatestOfEach", func(t *testing.T) {
		repositories := binding.Open(t)
		last := func(outcome, number string) repository.LastChecks {
			return repository.LastChecks{Outcome: outcome, ChangeProposal: json.RawMessage(`{"integration":"test","number":` + number + `}`)}
		}
		item := endedUnrecordedActivation(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts[0].State, item.LastChecks = repository.AttemptCompleted, last("failed", "2")
		item = saved(t, repositories, item)

		second := attemptOf(2, testDefinition.Hash, repository.AttemptActive, "3")
		second.Started = started
		second.Activations[0].State = repository.ActivationEnded
		declare(&second.Activations[0])
		for _, evaluated := range []struct{ id, stage, outcome string }{{"activation-4", "ci", "passed"}, {"activation-5", "merge", "conflicted"}} {
			checks := checksEvaluation()
			checks.ClaimedUntil = time.Time{}
			second.Activations = append(second.Activations, repository.Activation{
				ID: evaluated.id, Stage: evaluated.stage, Trigger: "proposal.published", State: repository.ActivationEnded, Checks: &checks,
				Outcome: evaluated.outcome, OutcomeHead: checks.Head, OutcomeSummary: "Decided.", OutcomeOperation: "checks-" + evaluated.id,
			})
		}
		item.Attempts = append(item.Attempts, second)
		text := item.Texts[0]
		text.Title, text.Operation = "A better title", "edit-1"
		item.Texts = append(item.Texts, text)
		item.ChangeProposal, item.LastChecks = changeProposalReference, last("passed", "3")
		item = saved(t, repositories, item)

		got := one(t, repositories, active)
		if !sameJSONValue(got.ChangeProposal, changeProposalReference) || !sameJSONValue(got.LastChecks.ChangeProposal, item.LastChecks.ChangeProposal) {
			t.Errorf("List() tells the Change Proposal %s and checks of %s, want %s and %s", got.ChangeProposal, got.LastChecks.ChangeProposal, changeProposalReference, item.LastChecks.ChangeProposal)
		}
		if got.Title != "A better title" || !got.Started.Equal(started) || got.LastChecks.Outcome != "passed" || got.ActiveStage != "" {
			t.Errorf("List() = %+v, want the title, the start, and the checks of the second Attempt, which is idle", got)
		}
		if read, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || read.LastChecks.Outcome != "passed" || !sameJSONValue(read.LastChecks.ChangeProposal, item.LastChecks.ChangeProposal) {
			t.Errorf("Get() = (last checks %+v, %v), want %+v", read.LastChecks, err, item.LastChecks)
		}
		for name, broken := range map[string]repository.LastChecks{
			"an outcome of no checks": last("conflicted", "3"), "no Change Proposal": {Outcome: "passed"}, "no outcome": last("", "3"),
		} {
			next := item.Clone()
			next.LastChecks = broken
			if _, err := repositories.WorkItems.Save(t.Context(), next); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Save() of last checks with %s error = %v, want ErrInvalid", name, err)
			}
		}
	})

	t.Run("ListTellsTheChangeProposal", func(t *testing.T) {
		repositories := binding.Open(t)
		item := newWorkItem("work-item-1", "x")
		item.ChangeProposal = changeProposalReference
		if _, err := repositories.WorkItems.Create(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		if got := one(t, repositories, repository.StandingNotStarted); !sameJSONValue(got.ChangeProposal, changeProposalReference) {
			t.Errorf("List() tells the Change Proposal %s, want %s", got.ChangeProposal, changeProposalReference)
		}
	})
}
