package repositorytest

// Phase-two V2 review fix round 1 (I7): the emitted events (plan section 3.4,
// Q4, Q18) and the ordered effect queue (Q14) of the Work Item aggregate, on
// every binding. These tests pin the repository API that V2 added:
//
//	type WorkItem struct {
//		...
//		Events  []Event  // in emission order, append-only
//		Effects []Effect // the ordered effect queue, append-only
//	}
//	// DueEffects returns, oldest first and at most limit, the IDs of the
//	// Work Items whose next effect is due at now (EffectDue). A Work Item
//	// whose next effect FAILED is never due.
//	DueEffects(ctx context.Context, now time.Time, limit int) ([]string, error)
//
// An emitted event never changes and is never removed; its identity is
// unique, it names its Attempt, its source activation and Stage, a JSON
// object payload if any, and either the activation it created in its own
// Attempt or nothing, with a known refusal of a refused activation. The
// effects run strictly in queue order: no effect ends DONE or FAILED after
// an effect that has not taken effect, and nothing after a FAILED effect
// ever ends. An ended effect never changes, an effect's identity and
// position never change, and its tries never decrease. "Oldest first" is the
// order of the time the next effect is due, NotBefore, an effect without one
// first, and by Work Item ID among equal times.

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// effectsEpoch is the time of the effect fixtures, exact to the microsecond
// so that a binding with microsecond timestamps stores it unchanged.
var effectsEpoch = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func runEventsAndEffects(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("SaveStoresEventsAndEffects", func(t *testing.T) {
		repositories := open(t)
		item := withEventsAndEffects(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantEventsAndEffects(t, "Get()", got, item)

		// Events and effects are appended, and an effect's try is recorded.
		// An event that routed a human trigger's budget refusal records the
		// trigger occurrence (M7-Q39).
		routed := event("event-3", "work.exhausted", repository.RefusalBudgetExhausted, "")
		routed.Occurrence = "delivery-3"
		got.Events = append(got.Events, routed)
		// An event sent to the Source Work Item activates nothing here, and
		// events that Started Work Items sent name their senders, with a
		// Stage or without, refused or not (M7-Q24, Q36, Q78).
		got.Events = append(got.Events, sentToSource("event-4"), receivedFrom("event-5", "development", repository.RefusalAttemptInactive),
			receivedFrom("event-6", "", ""))
		// An event of an outcome that completed the Attempt, from a
		// Definition snapshot older than the rule that refuses one, is
		// refused ATTEMPT_COMPLETED (M7-Q38).
		got.Events = append(got.Events, event("event-7", "work.checked", repository.RefusalAttemptCompleted, ""))
		got.Effects[1].Tries, got.Effects[1].LastError = 3, "a later failure"
		got.Effects[1].NotBefore, got.Effects[1].ClaimedUntil = effectsEpoch.Add(4*time.Minute), time.Time{}
		got.Effects = append(got.Effects, effect("effect-3", "github_comment", "Done.", repository.EffectPending))
		// An action on the Change Proposal records the one it acts on, or,
		// queued without one, is SKIPPED at once (phase-two V10).
		got.Effects = append(got.Effects, onChangeProposal("effect-4", repository.EffectPending, changeProposalReference),
			onChangeProposal("effect-5", repository.EffectSkipped, nil))
		saved, err := repositories.WorkItems.Save(t.Context(), got)
		if err != nil {
			t.Fatalf("Save() of appended events and effects error = %v", err)
		}
		wantEventsAndEffects(t, "Save() of appended events and effects", saved, got)
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantEventsAndEffects(t, "Get() after appending", again, got)

		// Get returns copies.
		again.Events[0].Payload[0] = ' '
		again.Events[1].Name = "changed.event"
		again.Effects[0].Value = "changed"
		fresh, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantEventsAndEffects(t, "Get() after a caller changed its copy", fresh, got)
	})
	t.Run("SaveStoresAFailedEffectAndTheEffectsQueuedAfterIt", func(t *testing.T) {
		repositories := open(t)
		item := withFailedEffect(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantEventsAndEffects(t, "Get()", got, item)
	})
	runEventAndEffectInvariants(t, binding)
	runDueEffects(t, binding)
	runDueEffectsAfterAnIgnoredFailure(t, binding)
	runDueEffectsInRecordingOrder(t, binding)
	t.Run("SaveStoresTheOptionsOfAnEffect", func(t *testing.T) {
		repositories := open(t)
		item := withEventsAndEffects(repositories, t, create(t, repositories, "work-item-1"))
		created := effect("effect-3", "github_issue_create", "", repository.EffectPending)
		created.IncludeAgentOutput, created.Options = true, `{"labels":["planned"],"title_prefix":"Plan: "}`
		created.Tries, created.FirstTry = 1, effectsEpoch
		item.Effects = append(item.Effects, created)
		item = saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantEventsAndEffects(t, "Get() of an effect with options", got, item)
	})
}

// runEventAndEffectInvariants checks that Save rejects every change that
// breaks an invariant of the events or the effect queue with ErrInvalid and
// stores nothing.
func runEventAndEffectInvariants(t *testing.T, binding Binding) {
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		// Events are append-only and never change (section 3.4).
		{"EventsAreNeverRemoved", withEventsAndEffects, func(item *repository.WorkItem) { item.Events = item.Events[:1] }},
		{"EventsKeepTheirOrder", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events[0], item.Events[1] = item.Events[1], item.Events[0]
		}},
		{"EventNameIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Events[0].Name = "other.event" }},
		{"EventPayloadIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events[1].Payload = json.RawMessage(`{"outcome":"published","summary":"Something else."}`)
		}},
		{"EventRevisionIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events[1].Revision = "dddddddddddddddddddddddddddddddddddddddd"
		}},
		{"EventProvenanceIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Events[1].SourceStage = "review" }},
		{"EventActivationIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Events[1].Activation = "" }},
		{"EventRefusalIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Events[0].Refusal = repository.RefusalAttemptCompleted }},
		{"EventOccurrenceIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Events[0].Occurrence = "delivery-1" }},
		// A trigger occurrence requests at most one activation or routed
		// event (M7-Q39).
		{"EventOccurrencesAreUnique", withEventsAndEffects, func(item *repository.WorkItem) {
			first, second := event("event-3", "work.exhausted", "", ""), event("event-4", "work.exhausted", "", "")
			first.Occurrence, second.Occurrence = "delivery-1", "delivery-1"
			item.Events = append(item.Events, first, second)
		}},
		{"EventDirectionIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Events[1].ToSource = true }},
		{"EventSenderIsImmutable", withReceivedEvents, func(item *repository.WorkItem) { item.Events[2].Sender = "work-item-3" }},
		// An event goes to the Source Work Item or comes from a Started Work
		// Item, never both, and only a received event is refused for an
		// inactive Attempt (M7-Q24, Q36).
		{"SentEventActivatesNothing", withEventsAndEffects, func(item *repository.WorkItem) {
			added := sentToSource("event-3")
			added.Activation = "activation-2"
			item.Events = append(item.Events, added)
		}},
		{"SentEventIsRefusedNothing", withEventsAndEffects, func(item *repository.WorkItem) {
			added := sentToSource("event-3")
			added.Refusal = repository.RefusalBudgetExhausted
			item.Events = append(item.Events, added)
		}},
		{"ReceivedEventIsNotSentOn", withEventsAndEffects, func(item *repository.WorkItem) {
			added := receivedFrom("event-3", "development", "")
			added.ToSource = true
			item.Events = append(item.Events, added)
		}},
		{"ReceivedEventNamesNoSourceActivation", withEventsAndEffects, func(item *repository.WorkItem) {
			added := receivedFrom("event-3", "development", "")
			added.SourceActivation = "activation-1"
			item.Events = append(item.Events, added)
		}},
		{"ReceivedEventComesFromAnotherWorkItem", withEventsAndEffects, func(item *repository.WorkItem) {
			added := receivedFrom("event-3", "development", "")
			added.Sender = item.ID
			item.Events = append(item.Events, added)
		}},
		{"OwnEventIsNotRefusedForAnInactiveAttempt", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events = append(item.Events, event("event-3", "work.again", repository.RefusalAttemptInactive, ""))
		}},
		{"ReceivedEventIsNotRefusedForACompletedAttempt", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events = append(item.Events, receivedFrom("event-3", "development", repository.RefusalAttemptCompleted))
		}},
		// Every event is whole.
		{"EventIDsAreUnique", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events = append(item.Events, event("event-1", "work.again", "", ""))
		}},
		{"EventNeedsAName", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events = append(item.Events, event("event-3", "", "", ""))
		}},
		{"EventNeedsItsSourceActivation", withEventsAndEffects, func(item *repository.WorkItem) {
			added := event("event-3", "work.again", "", "")
			added.SourceActivation = ""
			item.Events = append(item.Events, added)
		}},
		{"EventNeedsItsSourceStage", withEventsAndEffects, func(item *repository.WorkItem) {
			added := event("event-3", "work.again", "", "")
			added.SourceStage = ""
			item.Events = append(item.Events, added)
		}},
		{"EventNamesAnAttemptOfTheWorkItem", withEventsAndEffects, func(item *repository.WorkItem) {
			added := event("event-3", "work.again", "", "")
			added.Attempt = 2
			item.Events = append(item.Events, added)
		}},
		{"EventPayloadIsAJSONObject", withEventsAndEffects, func(item *repository.WorkItem) {
			added := event("event-3", "work.again", "", "")
			added.Payload = json.RawMessage(`["published"]`)
			item.Events = append(item.Events, added)
		}},
		{"EventActivatesAnActivationOfItsAttempt", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events = append(item.Events, event("event-3", "work.again", "", "activation-9"))
		}},
		{"RefusedEventActivatesNothing", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events = append(item.Events, event("event-3", "work.again", repository.RefusalBudgetExhausted, "activation-2"))
		}},
		{"UnknownEventRefusal", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Events = append(item.Events, event("event-3", "work.again", "LATER", ""))
		}},
		// The effect queue is append-only, and an effect's identity and
		// position never change (Q14).
		{"EffectsAreNeverRemoved", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects = item.Effects[:1] }},
		{"EffectKindIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].Kind = "github_label_remove" }},
		{"EffectValueIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].Value = "work:other" }},
		{"EffectActivationIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].Activation = "activation-2" }},
		{"EffectIDIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].ID = "effect-9" }},
		{"EffectsKeepTheirPositions", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, effect("effect-3", "github_comment", "Done.", repository.EffectPending))
			item.Effects[1], item.Effects[2] = item.Effects[2], item.Effects[1]
		}},
		// An ended effect never changes, and tries never decrease.
		{"DoneEffectStaysDone", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[0].State = repository.EffectPending }},
		{"DoneEffectNeverChanges", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[0].LastError = "a late failure" }},
		{"FailedEffectStaysFailed", withFailedEffect, func(item *repository.WorkItem) { item.Effects[1].State = repository.EffectDone }},
		{"FailedEffectIsNeverRetried", withFailedEffect, func(item *repository.WorkItem) {
			item.Effects[1].State, item.Effects[1].Tries = repository.EffectPending, 9
		}},
		{"EffectTriesNeverDecrease", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].Tries = 1 }},
		// Effects end strictly in queue order, and nothing ends after a
		// FAILED effect.
		{"EffectNeverEndsBeforeAnEarlierEffect", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, effect("effect-3", "github_comment", "Done.", repository.EffectDone))
		}},
		{"EffectNeverFailsBeforeAnEarlierEffect", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, effect("effect-3", "github_comment", "Done.", repository.EffectFailed))
		}},
		{"NoEffectEndsAfterAFailedEffect", withFailedEffect, func(item *repository.WorkItem) { item.Effects[2].State = repository.EffectDone }},
		// Every effect is whole.
		{"EffectIDsAreUnique", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, effect("effect-1", "github_comment", "Done.", repository.EffectPending))
		}},
		{"EffectNeedsAKind", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, effect("effect-3", "", "Done.", repository.EffectPending))
		}},
		{"UnknownEffectState", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, effect("effect-3", "github_comment", "Done.", "RUNNING"))
		}},
		{"EffectNamesAnActivationOfItsAttempt", withEventsAndEffects, func(item *repository.WorkItem) {
			added := effect("effect-3", "github_comment", "Done.", repository.EffectPending)
			added.Activation = "activation-9"
			item.Effects = append(item.Effects, added)
		}},
		{"EffectNamesAnAttemptOfTheWorkItem", withEventsAndEffects, func(item *repository.WorkItem) {
			added := effect("effect-3", "github_comment", "Done.", repository.EffectPending)
			added.Attempt = 2
			item.Effects = append(item.Effects, added)
		}},
		// An action on the Change Proposal that took effect names the one it
		// acted on, and its target never changes once it names one (phase-two
		// V10).
		{"ChangeProposalActionNamesItsChangeProposal", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = []repository.Effect{item.Effects[0], done(item.Effects[1]), done(onChangeProposal("effect-3", repository.EffectPending, nil))}
		}},
		{"ANamedChangeProposalIsImmutable", withChangeProposalAction, func(item *repository.WorkItem) {
			item.Effects[2].ChangeProposal = json.RawMessage(`{"integration":"test","number":3}`)
		}},
		{"ANamedChangeProposalStays", withChangeProposalAction, func(item *repository.WorkItem) { item.Effects[2].ChangeProposal = nil }},
		{"OnlyAChangeProposalActionNamesOne", withEventsAndEffects, func(item *repository.WorkItem) {
			added := effect("effect-3", "github_comment", "Done.", repository.EffectPending)
			added.ChangeProposal = changeProposalReference
			item.Effects = append(item.Effects, added)
		}},
		{"ChangeProposalActionNamesItsChangeProposalInJSON", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, onChangeProposal("effect-3", repository.EffectPending, json.RawMessage(`{"number":`)))
		}},
		{"SkippedChangeProposalActionHadNoChangeProposal", withEventsAndEffects, func(item *repository.WorkItem) {
			item.Effects = append(item.Effects, onChangeProposal("effect-3", repository.EffectSkipped, changeProposalReference))
		}},
		{"EffectTargetIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].OnChangeProposal = true }},
		// M6-Q10: the options of an action's kind, such as a new Issue's
		// labels, are a JSON object and never change once queued.
		{"EffectOptionsAreImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].Options = `{"labels":["a"]}` }},
		{"EffectFirstTryIsImmutable", withEventsAndEffects, func(item *repository.WorkItem) { item.Effects[1].FirstTry = effectsEpoch.Add(time.Hour) }},
		{"EffectOptionsAreAJSONObject", withEventsAndEffects, func(item *repository.WorkItem) {
			added := effect("effect-3", "github_issue_create", "", repository.EffectPending)
			added.Options = `["a"]`
			item.Effects = append(item.Effects, added)
		}},
		{"EffectTriesAreNotNegative", withEventsAndEffects, func(item *repository.WorkItem) {
			added := effect("effect-3", "github_comment", "Done.", repository.EffectPending)
			added.Tries = -1
			item.Effects = append(item.Effects, added)
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			before := cloneAggregate(item)
			changed := cloneAggregate(item)
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after a rejected Save()", got, before)
			wantEventsAndEffects(t, "Get() after a rejected Save()", got, before)
		})
	}
}

// runDueEffects checks DueEffects: the Work Items whose next effect is due,
// oldest first, at most limit.
func runDueEffects(t *testing.T, binding Binding) {
	t.Run("DueEffectsReturnsTheDueWorkItemsOldestFirst", func(t *testing.T) {
		repositories := binding.Open(t)
		now := effectsEpoch
		pending := func(notBefore, claimedUntil time.Time) repository.Effect {
			due := effect("", "github_label_add", "work:started", repository.EffectPending)
			due.NotBefore, due.ClaimedUntil = notBefore, claimedUntil
			return due
		}
		done := effect("", "github_label_add", "work:started", repository.EffectDone)
		done.Tries, done.FinishedAt = 1, now.Add(-3*time.Hour)
		failed := effect("", "github_label_add", "work:started", repository.EffectFailed)
		failed.Tries, failed.FinishedAt, failed.LastError = 8, now.Add(-3*time.Hour), "the label could not be added"
		issue := 0
		for _, queue := range []struct {
			id      string
			effects []repository.Effect
		}{
			// Due: an effect without NotBefore, and retries that were due
			// two hours, one hour, and half an hour ago, the last one after
			// a DONE effect.
			{"work-item-due-at-once", []repository.Effect{pending(time.Time{}, time.Time{})}},
			{"work-item-due-1h-ago", []repository.Effect{pending(now.Add(-time.Hour), time.Time{})}},
			{"work-item-due-2h-ago", []repository.Effect{pending(now.Add(-2*time.Hour), now.Add(-time.Hour))}},
			{"work-item-due-after-done", []repository.Effect{done, pending(now.Add(-30*time.Minute), time.Time{})}},
			{"work-item-due-now", []repository.Effect{pending(now, now)}},
			// Not due: a later retry, a claim that holds, a FAILED next
			// effect with a due effect after it, a later next effect before
			// a due one, and a queue that is all DONE.
			{"work-item-retry-later", []repository.Effect{pending(now.Add(time.Minute), time.Time{})}},
			{"work-item-claimed", []repository.Effect{pending(now.Add(-time.Hour), now.Add(time.Minute))}},
			{"work-item-failed", []repository.Effect{done, failed, pending(time.Time{}, time.Time{})}},
			{"work-item-in-order", []repository.Effect{pending(now.Add(time.Hour), time.Time{}), pending(time.Time{}, time.Time{})}},
			{"work-item-done", []repository.Effect{done, done}},
			{"work-item-no-effects", nil},
		} {
			issue++
			item := activeAttempt(repositories, t, createWithIssue(t, repositories, queue.id, issue))
			for index, queued := range queue.effects {
				queued.ID = fmt.Sprintf("%s-effect-%d", queue.id, index+1)
				item.Effects = append(item.Effects, queued)
			}
			saved(t, repositories, item)
		}
		want := []string{"work-item-due-at-once", "work-item-due-2h-ago", "work-item-due-1h-ago", "work-item-due-after-done", "work-item-due-now"}
		for _, limit := range []int{1, 2, 5, 100} {
			got, err := repositories.WorkItems.DueEffects(t.Context(), now, limit)
			if err != nil {
				t.Fatalf("DueEffects(limit %d) error = %v", limit, err)
			}
			if wanted := want[:min(limit, len(want))]; !slices.Equal(got, wanted) {
				t.Errorf("DueEffects(limit %d) = %q, want %q", limit, got, wanted)
			}
		}
		if got, err := repositories.WorkItems.DueEffects(t.Context(), now.Add(-3*time.Hour), 100); err != nil || !slices.Equal(got, []string{"work-item-due-at-once"}) {
			t.Errorf("DueEffects() three hours earlier = (%q, %v), want only the effect without NotBefore", got, err)
		}
	})
	// M7 slice S2 (M7-Q20): a tie of due times is broken by the order in
	// which the effects were recorded, no longer by Work Item ID
	// (runDueEffectsInRecordingOrder).
	t.Run("DueEffectsTiesByRecordingOrder", func(t *testing.T) {
		repositories := binding.Open(t)
		for index, id := range []string{"work-item-c", "work-item-a", "work-item-b"} {
			item := activeAttempt(repositories, t, createWithIssue(t, repositories, id, index+1))
			due := effect(id+"-effect", "github_label_add", "work:started", repository.EffectPending)
			due.NotBefore = effectsEpoch.Add(-time.Minute)
			item.Effects = append(item.Effects, due)
			saved(t, repositories, item)
		}
		got, err := repositories.WorkItems.DueEffects(t.Context(), effectsEpoch, 10)
		if err != nil || !slices.Equal(got, []string{"work-item-c", "work-item-a", "work-item-b"}) {
			t.Errorf("DueEffects() = (%q, %v), want the Work Items of one due time in the order their effects were recorded", got, err)
		}
	})
	t.Run("DueEffectsNeedsAPositiveLimit", func(t *testing.T) {
		repositories := binding.Open(t)
		for _, limit := range []int{0, -1} {
			if _, err := repositories.WorkItems.DueEffects(t.Context(), effectsEpoch, limit); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("DueEffects(limit %d) error = %v, want ErrInvalid", limit, err)
			}
		}
	})
}

// createWithIssue creates the Work Item id of the Issue numbered issue,
// so that Work Items of one test never share a Linked Issue.
func createWithIssue(t *testing.T, repositories repository.Repositories, id string, issue int) repository.WorkItem {
	t.Helper()
	for _, snapshot := range []repository.DefinitionSnapshot{testDefinition, otherDefinition} {
		if err := repositories.Snapshots.Put(t.Context(), snapshot); err != nil {
			t.Fatal(err)
		}
	}
	created, err := repositories.WorkItems.Create(t.Context(), workItemOf(id, "x", issue))
	if err != nil {
		t.Fatalf("Create(%s) error = %v", id, err)
	}
	return created
}

// event is an event of Attempt 1 that activation-1 of the development
// Stage emitted at the outcome's verified head.
func event(id, name string, refusal repository.Refusal, activation string) repository.Event {
	return repository.Event{
		ID: id, Attempt: 1, Name: name, SourceActivation: "activation-1", SourceStage: "development",
		Revision: "cccccccccccccccccccccccccccccccccccccccc", Payload: json.RawMessage(`{"outcome":"published","summary":"Added the greeting."}`),
		Activation: activation, Refusal: refusal,
	}
}

// sentToSource is an event of Attempt 1 that activation-1 of the
// development Stage sent to the Source Work Item (M7-Q24).
func sentToSource(id string) repository.Event {
	return repository.Event{
		ID: id, Attempt: 1, Name: "slice.finished", SourceActivation: "activation-1", SourceStage: "development",
		Payload: json.RawMessage(`{"outcome":"published","summary":"Added the greeting."}`), ToSource: true,
	}
}

// receivedFrom is an event of Attempt 1 that the Started Work Item
// work-item-2 sent from its Stage stage, or from no Stage, refused with
// refusal (M7-Q24).
func receivedFrom(id, stage string, refusal repository.Refusal) repository.Event {
	return repository.Event{
		ID: id, Attempt: 1, Name: "slice.finished", SourceStage: stage, Sender: "work-item-2", Refusal: refusal,
		Payload: json.RawMessage(`{"reason":"its Issue was closed","sender":{"name":"Issue #2","workflow":"slice"}}`),
	}
}

// withReceivedEvents stores withEventsAndEffects with an event that the
// Started Work Item work-item-2 sent, which activated nothing.
func withReceivedEvents(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withEventsAndEffects(repositories, t, item)
	item.Events = append(item.Events, receivedFrom("event-3", "development", ""))
	return saved(t, repositories, item)
}

// effect is an effect of activation-1 of Attempt 1.
func effect(id, kind, value string, state repository.EffectState) repository.Effect {
	return repository.Effect{ID: id, Attempt: 1, Activation: "activation-1", Kind: kind, Value: value, State: state}
}

// changeProposalReference is a provider's opaque Change Proposal reference.
var changeProposalReference = json.RawMessage(`{"integration":"test","number":2}`)

// onChangeProposal is a label action on the Change Proposal of reference.
func onChangeProposal(id string, state repository.EffectState, reference json.RawMessage) repository.Effect {
	added := effect(id, "github_label_add", "work:ready", state)
	added.OnChangeProposal, added.ChangeProposal = true, reference
	return added
}

// withEventsAndEffects stores Attempt 1 with its active development
// activation and the review activation it activated, two events, the second
// of which created the review activation, and two effects: one DONE and one
// PENDING retry.
func withEventsAndEffects(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withAttempt(repositories, t, item, repository.AttemptActive)
	item.Participants = append(item.Participants, repository.Participant{ID: "participant-reviewer", Profile: "reviewer", SessionID: "session-reviewer"})
	item.Attempts[0].Activations = append(item.Attempts[0].Activations, repository.Activation{
		ID: "activation-2", Stage: "review", Trigger: "proposal.published", State: repository.ActivationPending,
		Participant: "participant-reviewer", TurnRequestID: "turn-request-2",
	})
	item.Events = []repository.Event{
		event("event-1", "work.again", repository.RefusalBudgetExhausted, ""),
		event("event-2", "proposal.published", "", "activation-2"),
	}
	done := effect("effect-1", "github_label_add", "work:started", repository.EffectDone)
	done.Tries, done.FinishedAt = 1, effectsEpoch.Add(-2*time.Minute)
	retry := effect("effect-2", "github_label_add", "work:published", repository.EffectPending)
	retry.Tries, retry.LastError, retry.FirstTry = 2, "GitHub answered 502", effectsEpoch.Add(-3*time.Minute)
	retry.NotBefore, retry.ClaimedUntil = effectsEpoch.Add(2*time.Minute), effectsEpoch.Add(time.Minute)
	item.Effects = []repository.Effect{done, retry}
	return saved(t, repositories, item)
}

// done is effect once it took effect.
func done(effect repository.Effect) repository.Effect {
	effect.State, effect.FinishedAt = repository.EffectDone, effectsEpoch
	return effect
}

// withChangeProposalAction stores withEventsAndEffects with an action that was
// queued without the Change Proposal it acts on, and names it since.
func withChangeProposalAction(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withEventsAndEffects(repositories, t, item)
	item.Effects = append(item.Effects, onChangeProposal("effect-3", repository.EffectPending, nil))
	item = saved(t, repositories, item)
	item.Effects[2].ChangeProposal = changeProposalReference
	item = saved(t, repositories, item)
	stored, err := repositories.WorkItems.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantEventsAndEffects(t, "Get() after the Change Proposal was named", stored, item)
	return item
}

// withFailedEffect stores Attempt 1 with its active development activation
// and an effect queue whose second effect FAILED, with a PENDING effect
// queued after it.
func withFailedEffect(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = withAttempt(repositories, t, item, repository.AttemptActive)
	done := effect("effect-1", "github_label_add", "work:started", repository.EffectDone)
	done.Tries, done.FinishedAt = 1, effectsEpoch.Add(-time.Hour)
	failed := effect("effect-2", "github_label_add", "work:published", repository.EffectFailed)
	failed.Tries, failed.FinishedAt, failed.LastError = 8, effectsEpoch, "the label could not be added"
	item.Effects = []repository.Effect{done, failed, effect("effect-3", "github_comment", "Done.", repository.EffectPending)}
	return saved(t, repositories, item)
}

func cloneAggregate(item repository.WorkItem) repository.WorkItem {
	clone := cloneWorkItem(item)
	clone.Events = slices.Clone(item.Events)
	for index := range clone.Events {
		clone.Events[index].Payload = slices.Clone(clone.Events[index].Payload)
	}
	clone.Effects = slices.Clone(item.Effects)
	for index := range clone.Effects {
		clone.Effects[index].ChangeProposal = slices.Clone(clone.Effects[index].ChangeProposal)
	}
	return clone
}

// wantEventsAndEffects compares the events, payloads as JSON data, and the
// effects, times as instants.
func wantEventsAndEffects(t *testing.T, what string, got, want repository.WorkItem) {
	t.Helper()
	if len(got.Events) != len(want.Events) {
		t.Errorf("%s: Events = %+v, want %+v", what, got.Events, want.Events)
	} else {
		for index := range got.Events {
			gotEvent, wantEvent := got.Events[index], want.Events[index]
			if !sameJSONValue(gotEvent.Payload, wantEvent.Payload) {
				t.Errorf("%s: Events[%d].Payload = %s, want %s", what, index, gotEvent.Payload, wantEvent.Payload)
			}
			gotEvent.Payload, wantEvent.Payload = nil, nil
			if !reflect.DeepEqual(gotEvent, wantEvent) {
				t.Errorf("%s: Events[%d] = %+v, want %+v", what, index, gotEvent, wantEvent)
			}
		}
	}
	if len(got.Effects) != len(want.Effects) {
		t.Errorf("%s: Effects = %+v, want %+v", what, got.Effects, want.Effects)
		return
	}
	for index := range got.Effects {
		gotEffect, wantEffect := got.Effects[index], want.Effects[index]
		times := [][2]time.Time{{gotEffect.NotBefore, wantEffect.NotBefore}, {gotEffect.ClaimedUntil, wantEffect.ClaimedUntil}, {gotEffect.FinishedAt, wantEffect.FinishedAt}, {gotEffect.FirstTry, wantEffect.FirstTry}}
		for _, pair := range times {
			if !pair[0].Equal(pair[1]) {
				t.Errorf("%s: Effects[%d] times (NotBefore, ClaimedUntil, FinishedAt, FirstTry) = (%s, %s, %s, %s), want (%s, %s, %s, %s)", what, index,
					gotEffect.NotBefore, gotEffect.ClaimedUntil, gotEffect.FinishedAt, gotEffect.FirstTry, wantEffect.NotBefore, wantEffect.ClaimedUntil, wantEffect.FinishedAt, wantEffect.FirstTry)
				break
			}
		}
		if !sameJSONValue(gotEffect.ChangeProposal, wantEffect.ChangeProposal) {
			t.Errorf("%s: Effects[%d] Change Proposal = %s, want %s", what, index, gotEffect.ChangeProposal, wantEffect.ChangeProposal)
		}
		gotEffect.NotBefore, gotEffect.ClaimedUntil, gotEffect.FinishedAt, gotEffect.FirstTry = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		wantEffect.NotBefore, wantEffect.ClaimedUntil, wantEffect.FinishedAt, wantEffect.FirstTry = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		gotEffect.ChangeProposal, wantEffect.ChangeProposal = nil, nil
		if !reflect.DeepEqual(gotEffect, wantEffect) {
			t.Errorf("%s: Effects[%d] = %+v, want %+v", what, index, gotEffect, wantEffect)
		}
	}
}

func sameJSONValue(left, right []byte) bool {
	if len(left) == 0 || len(right) == 0 {
		return len(left) == len(right)
	}
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	return reflect.DeepEqual(leftValue, rightValue)
}
