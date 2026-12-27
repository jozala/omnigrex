package repositorytest

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runInbox checks what the inbox reads (UI-Q22). The scenarios check which
// question rounds wait for their answer.
func runInbox(t *testing.T, binding Binding) {
	t.Run("TheEndOfAChangeProposalIsKept", func(t *testing.T) {
		repositories := binding.Open(t)
		item := completedAttempt(repositories, t, create(t, repositories, "work-item-1"))
		item.ChangeProposal = changeProposalReference
		for _, state := range []string{"closed", "", "merged"} {
			item.ChangeProposalEnd = repository.ChangeProposalEnd{State: state}
			if state != "" {
				item.ChangeProposalEnd.ChangeProposal = changeProposalReference
			}
			item = saved(t, repositories, item)
			read, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			listed, err := repositories.WorkItems.List(t.Context(), repository.ListFilter{Standing: repository.Standing(repository.AttemptCompleted)})
			if err != nil || len(listed) != 1 {
				t.Fatalf("List() = (%+v, %v), want one Work Item", listed, err)
			}
			for what, got := range map[string]repository.ChangeProposalEnd{"Get()": read.ChangeProposalEnd, "List()": listed[0].ChangeProposalEnd} {
				if got.State != state || (state != "") != sameJSONValue(got.ChangeProposal, changeProposalReference) {
					t.Errorf("%s tells the end %q of %s, want %q", what, got.State, got.ChangeProposal, state)
				}
			}
		}
		for name, broken := range map[string]repository.ChangeProposalEnd{
			"an unknown end": {State: "open", ChangeProposal: changeProposalReference}, "no Change Proposal": {State: "merged"},
			"no end": {ChangeProposal: changeProposalReference},
		} {
			next := item.Clone()
			next.ChangeProposalEnd = broken
			if _, err := repositories.WorkItems.Save(t.Context(), next); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Save() of a Change Proposal's end with %s error = %v, want ErrInvalid", name, err)
			}
		}
	})

	t.Run("ListLeavesWhatInvolvesAPerson", func(t *testing.T) {
		repositories := binding.Open(t)
		ann := repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann", ExternalID: "7"}
		// The account 7 of the Code Host is somebody else.
		namesake := repository.Person{Kind: repository.PersonGitHubUser, Name: "Ann", ExternalID: "7"}
		for index, by := range []repository.Person{ann, namesake} {
			created := newWorkItem([]string{"work-item-1", "work-item-2"}[index], "x")
			created.Texts[0].Author = by
			if _, err := repositories.WorkItems.Create(t.Context(), created); err != nil {
				t.Fatal(err)
			}
		}
		for index, by := range []repository.Person{ann, namesake} {
			wrote := omnigrexEntry("wrote")
			wrote.Author = by
			if _, err := repositories.Conversation.Record(t.Context(), create(t, repositories, []string{"work-item-3", "work-item-4"}[index]).ID, wrote); err != nil {
				t.Fatal(err)
			}
		}
		edited := create(t, repositories, "work-item-5")
		revision := edited.Texts[0]
		revision.Author, revision.Title, revision.Operation = ann, "A better title", "edit-1"
		edited.Texts = append(edited.Texts, revision)
		saved(t, repositories, edited)
		for person, want := range map[string][]string{"7": {"work-item-5", "work-item-3", "work-item-1"}, "Ann": nil} {
			listed, err := repositories.WorkItems.List(t.Context(), repository.ListFilter{Standing: repository.StandingNotStarted, Involving: person})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, item := range listed {
				got = append(got, item.ID)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("the Work Items that involve %s are %q, want %q", person, got, want)
			}
		}
	})

	// The needs are those of the latest Attempt alone, and of the Work Items
	// that are asked for.
	t.Run("NeedsAreThoseOfTheLatestAttempt", func(t *testing.T) {
		repositories := binding.Open(t)
		handedOff := handedOffAttempt(repositories, t, create(t, repositories, "work-item-1"))
		again := completedAttempt(repositories, t, create(t, repositories, "work-item-2"))
		second := attemptOf(2, testDefinition.Hash, repository.AttemptCompleted, "3")
		second.Activations[0].State = repository.ActivationEnded
		declare(&second.Activations[0])
		second.Activations[0].OutcomeSummary, second.Activations[0].OutcomeOperation = "Added the key.", "operation-2"
		second.Activations[0].RedactedOutcomeSummary = "Added the [REDACTED]."
		again.Attempts = append(again.Attempts, second)
		again = saved(t, repositories, again)
		quiet := activeAttempt(repositories, t, create(t, repositories, "work-item-3"))
		waits := waiting(repositories, t, create(t, repositories, "work-item-4"))
		completedAttempt(repositories, t, create(t, repositories, "work-item-5"))

		needs, err := repositories.WorkItems.Needs(t.Context(), []string{handedOff.ID, again.ID, quiet.ID, waits.ID})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range []repository.WorkItem{handedOff, again, quiet, waits} {
			if want := item.Needs(conversation(t, repositories, item.ID), collaboration.State{}); !sameNeeds(t, needs[item.ID], want) {
				t.Errorf("Needs() of %s = %+v, want %+v", item.ID, needs[item.ID], want)
			}
		}
		if got := needs[handedOff.ID]; len(got) != 1 || got[0].Entry.Kind != repository.EntryHandoff || got[0].Attempt.Handoff.Detail != handedOff.Attempts[0].Handoff.Detail {
			t.Errorf("Needs() of the Work Item in Human Handoff = %+v, want the Human Handoff", got)
		}
		if got := needs[again.ID]; len(got) != 1 || got[0].Attempt.Activations[0].RedactedOutcomeSummary != "Added the [REDACTED]." {
			t.Errorf("Needs() of the Work Item with two Attempts = %+v, want the outcome of the second one", got)
		}
		if len(needs) != 2 {
			t.Errorf("Needs() = %+v, want nothing for the Work Items that need nothing or were not asked for", needs)
		}
	})
}

// sameNeeds compares needs as JSON, in which an empty list is what none is.
func sameNeeds(t *testing.T, got, want []repository.Need) bool {
	t.Helper()
	left, leftErr := json.Marshal(got)
	right, rightErr := json.Marshal(want)
	if leftErr != nil || rightErr != nil {
		t.Fatal(leftErr, rightErr)
	}
	return sameJSONValue(left, right)
}
