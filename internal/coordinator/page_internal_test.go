package coordinator

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The engine ends a Stage and starts the next one at one moment, and may do more
// then, so the timeline tells what happened together in the order in which one
// led to the other (UI-Q7). A Stage that never started and a time that was not
// recorded have no entry.
func TestTheTimelineTellsWhatHappenedTogetherInItsOrder(t *testing.T) {
	began := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	then := began.Add(time.Hour)
	item := repository.WorkItem{Attempts: []repository.Attempt{
		{Number: 1, State: repository.AttemptCompleted, Activations: []repository.Activation{
			{ID: "a1", Stage: "unrecorded", State: repository.ActivationEnded, Ended: began},
		}},
		{Number: 2, State: repository.AttemptHumanHandoff, Started: began, Handoff: &repository.Handoff{Cause: repository.HandoffNoOutcome, At: then}, Activations: []repository.Activation{
			{ID: "a2", Stage: "develop", State: repository.ActivationEnded, Started: began, Ended: then},
			{ID: "a3", Stage: "superseded", State: repository.ActivationEnded, Ended: then, Dropped: repository.DropSuperseded},
			{ID: "a4", Stage: "review", State: repository.ActivationEnded, Started: then, Ended: then},
		}},
		{Number: 3, State: repository.AttemptCancelled, Started: then, Ended: then, Activations: []repository.Activation{
			{ID: "a5", Stage: "develop", State: repository.ActivationEnded, Started: then, Ended: then},
		}},
	}}
	entry := func(kind repository.EntryKind, activation, text string, at time.Time) said {
		return said{Entry: repository.Entry{Kind: kind, Activation: activation, At: at}, text: text}
	}
	handoff := entry(repository.EntryHandoff, "a4", "", then)
	handoff.Attempt = 2
	var got []string
	for _, told := range (&Coordinator{}).timeline(item, []said{
		entry(repository.EntryHumanAction, "", "Resumed.", began),
		entry(repository.EntryMessage, "", "Written earlier, and read later.", began.Add(-time.Hour)),
		entry(repository.EntryOutcome, "a2", "Developed.", then.Add(123)),
		entry(repository.EntryOutcome, "a4", "Reviewed.", then),
		handoff,
		entry(repository.EntryHumanAction, "", "Resumed again.", then),
	}) {
		got = append(got, strings.TrimSpace(string(told.Kind)+" "+told.Stage+told.Text))
	}
	want := []string{
		"message Written earlier, and read later.",
		"human_action Resumed.", "attempt_started", "stage_started develop",
		"human_action Resumed again.", "outcome develop" + "Developed.", "stage_ended develop",
		"stage_started review", "outcome review" + "Reviewed.", "stage_ended review", "human_handoff",
		"attempt_started", "stage_started develop", "stage_ended develop", "attempt_cancelled",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the timeline is\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The plans of before Omnigrex kept conversations stay on the page.
func TestAPlanWithoutAnEntryIsListedWithTheEndOfItsStage(t *testing.T) {
	ended := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	item := repository.WorkItem{Attempts: []repository.Attempt{{Activations: []repository.Activation{
		{ID: "a1", PlanRevision: 1, Ended: ended}, {ID: "a2", PlanRevision: 2, Ended: ended.Add(time.Hour)},
	}}}}
	conversation := []said{{
		Entry:    repository.Entry{Kind: repository.EntryStageOutput, Activation: "a2", At: ended.Add(time.Minute)},
		declared: repository.Declaration{PlanRevision: 2},
	}}
	want := []PlanRevision{{Reference: "P1", WrittenAt: ended}, {Reference: "P2", WrittenAt: ended.Add(time.Minute)}}
	if got := writtenPlans(item, conversation); !slices.Equal(got, want) {
		t.Errorf("the plan revisions are %+v, want %+v", got, want)
	}
}

// An Attempt records when a merge ended it, at once or with the closing of the
// Work Item that the merge caused, as it does for every other end.
func TestAMergeRecordsWhenItEndedTheAttempt(t *testing.T) {
	merging := func(closes string) definition.Definition {
		return parsed(t, "merge", "version: 1\n"+closes+`stages:
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, {change_proposal: {optional: true}}]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_event: review.approved
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        ends_attempt: true
`)
	}
	for name, tc := range map[string]struct {
		definition definition.Definition
		closed     bool
	}{
		"at once":          {definition: merging("")},
		"with the closing": {definition: merging("close_on_merge: false\n"), closed: true},
	} {
		t.Run(name, func(t *testing.T) {
			item := activeItem("item-1", "merge", "merge")
			activation := &item.Attempts[0].Activations[0]
			activation.TurnRequestID, activation.Checks = "", &repository.ChecksEvaluation{}
			activation.Outcome = "merged"
			changed := newEngine(&item, tc.definition)
			changed.now = endingNow
			changed.end(0, &definition.Declaration{Outcome: "merged", EndsAttempt: true}, handoffEnding{})
			if tc.closed {
				changed.closeAttempt(reasonMerged)
			}
			if attempt := item.Attempts[0]; attempt.State != repository.AttemptCompleted || !attempt.Ended.Equal(endedAtNow) {
				t.Errorf("the Attempt is %s and ended at %s, want it completed at %s", attempt.State, attempt.Ended, endedAtNow)
			}
		})
	}
}
