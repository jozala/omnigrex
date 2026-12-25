package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

// M7 slice S3 (M7-Q24, Q36, Q37, Q38, Q39, Q63, Q78; design section 3.5):
// the engine's side of events sent to the Source Work Item, below the
// scenarios: how a source receives them, how a sender records and queues
// their deliveries, and that every change stays valid for the repository.

// sourceDefinition is a milestone whose dispatch Stage, of budget
// activations, wakes for slice.finished from its Started Work Items, and
// whose on_limit_exhausted routes to its triage Stage when routes is set.
func sourceDefinition(t *testing.T, budget string, routes bool) definition.Definition {
	t.Helper()
	exhausted, triage := "", ""
	if routes {
		exhausted = "    on_limit_exhausted:\n      - omnigrex_event: dispatch.exhausted\n"
		triage = `  triage:
    profile: dispatcher
    instructions: Triage the exhausted milestone.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: dispatch.exhausted
    outcomes:
      triaged:
        kind: done
`
	}
	return parsed(t, "milestone", `version: 1
stages:
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items that can start now.
    inputs: [work_item, {event: {optional: true}}]
    max_activations_per_attempt: `+budget+`
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: slice.finished
        from: started
`+exhausted+`    outcomes:
      dispatched:
        kind: done
      blocked:
        kind: blocked
`+triage)
}

// senderDefinition is a slice whose implemented outcome ends the Attempt
// and sends slice.finished to the source, whose asks outcome waits and
// sends slice.asks, and whose hooks send slice.stopped and slice.cancelled.
func senderDefinition(t *testing.T) definition.Definition {
	t.Helper()
	return parsed(t, "slice", `version: 1
on_handoff:
  - omnigrex_event: slice.stopped
    to: source
on_cancel:
  - omnigrex_event: slice.cancelled
    to: source
  - github_comment: The slice was cancelled.
stages:
  implement:
    profile: developer
    instructions: Implement the Issue.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      implemented:
        kind: done
        ends_attempt: true
        actions:
          - github_comment: Implemented.
          - omnigrex_event: slice.finished
            to: source
      asks:
        kind: needs_human_input
        actions:
          - omnigrex_event: slice.asks
            to: source
      blocked:
        kind: blocked
`)
}

func parsed(t *testing.T, name, content string) definition.Definition {
	t.Helper()
	parsed, err := definition.Parse(".omnigrex/workflows/"+name+".yaml", []byte(content))
	if err != nil {
		t.Fatalf("parse the %s Definition: %v", name, err)
	}
	return parsed
}

// activeItem is a Work Item of workflow whose first Attempt runs its first
// activation of stage.
func activeItem(id, workflow, stage string) repository.WorkItem {
	activation := activationIdentity(id, 1, 1)
	item := repository.WorkItem{
		ID: id, Repository: repository.CodeRepository{ID: 9123, Owner: "acme", Name: "widgets"}, Issue: repository.LinkedIssue{ID: 7001, Number: 1}, Workflow: workflow,
		Texts: []repository.TextRevision{{
			Title: "Add a greeting", At: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC),
			Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "4101"},
		}},
		Attempts: []repository.Attempt{{
			Number: 1, Definition: strings.Repeat("a", 64), SourceCommit: strings.Repeat("b", 40), State: repository.AttemptActive,
			Activations: []repository.Activation{{
				ID: activation, Stage: stage, Trigger: definition.EventWorkflowStarted, State: repository.ActivationActive, TurnRequestID: activation,
			}},
		}},
	}
	participant := participantFor(&item, stage+"-profile")
	item.Attempts[0].Activations[0].Participant = participant.ID
	return item
}

func newEngine(item *repository.WorkItem, parsed definition.Definition) *engine {
	return &engine{item: item, attempt: len(item.Attempts) - 1, definition: parsed, now: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)}
}

// received is an event that the Started Work Item sender sent.
func received(sender, name string) repository.Event {
	payload := encodePayload(eventPayload{Outcome: "implemented", Summary: "Done.", Sender: &eventSender{Name: "Issue #2", Workflow: "slice"}})
	return repository.Event{ID: receivedEvent(sender, sender+".1.1:outcome:1"), Name: name, SourceStage: "implement", Sender: sender, Payload: payload}
}

// wantValid checks that the repository accepts the Work Item as stored,
// with a stored snapshot in place of its Attempts' Definitions.
func wantValid(t *testing.T, item repository.WorkItem) {
	t.Helper()
	repositories := repositorymemory.New()
	canonical := []byte(`{"name":"x"}`)
	digest := sha256.Sum256(canonical)
	snapshot := repository.DefinitionSnapshot{Hash: hex.EncodeToString(digest[:]), Canonical: canonical}
	if err := repositories.Snapshots.Put(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	for index := range item.Attempts {
		item.Attempts[index].Definition = snapshot.Hash
	}
	item.DeclaredAt = time.Now()
	if _, err := repositories.WorkItems.Create(context.Background(), item); err != nil {
		t.Fatalf("the repository refuses the changed Work Item: %v", err)
	}
}

func TestSourceReceivesAnEventAsAnyEventRequestsItsStage(t *testing.T) {
	item := activeItem("source", "milestone", "dispatch")
	changed := newEngine(&item, sourceDefinition(t, "5", false))
	first := changed.receive(received("slice-1", "slice.finished"))
	second := changed.receive(received("slice-2", "slice.finished"))
	unsubscribed := changed.receive(received("slice-3", "slice.unknown"))

	activations := item.Attempts[0].Activations
	if len(activations) != 3 || activations[1].Dropped != repository.DropSuperseded || activations[2].State != repository.ActivationPending {
		t.Fatalf("activations = %+v, want the first request superseded by the second, which waits for the running activation", activations)
	}
	if first.Activation != activations[1].ID || second.Activation != activations[2].ID || first.Refusal != "" || second.Refusal != "" {
		t.Errorf("received events = %+v, %+v, want each to name its request", first, second)
	}
	if unsubscribed.Activation != "" || unsubscribed.Refusal != "" {
		t.Errorf("unsubscribed event = %+v, want it recorded, starting nothing, and refused by nothing", unsubscribed)
	}
	wantValid(t, item)
}

func TestSourceRefusesAnEventWhileItsAttemptIsNotActive(t *testing.T) {
	for name, state := range map[string]repository.AttemptState{
		"in Human Handoff": repository.AttemptHumanHandoff, "completed": repository.AttemptCompleted, "cancelled": repository.AttemptCancelled,
	} {
		t.Run(name, func(t *testing.T) {
			item := activeItem("source", "milestone", "dispatch")
			item.Attempts[0].State = state
			item.Attempts[0].Activations[0].State = repository.ActivationEnded
			if state == repository.AttemptHumanHandoff {
				item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffBlocked, Activation: item.Attempts[0].Activations[0].ID, Detail: "Blocked."}
			}
			changed := newEngine(&item, sourceDefinition(t, "5", false))
			event := changed.receive(received("slice-1", "slice.finished"))
			if event.Refusal != repository.RefusalAttemptInactive || event.Activation != "" || len(item.Attempts[0].Activations) != 1 {
				t.Errorf("event = %+v, activations = %+v, want it refused ATTEMPT_INACTIVE, starting nothing", event, item.Attempts[0].Activations)
			}
		})
	}
	t.Run("completing", func(t *testing.T) {
		item := activeItem("source", "milestone", "dispatch")
		activation := item.Attempts[0].Activations[0].ID
		item.Effects = []repository.Effect{{ID: activation + ":end:0", Attempt: 1, Activation: activation, Kind: effectCompleteAttempt, State: repository.EffectPending}}
		changed := newEngine(&item, sourceDefinition(t, "5", false))
		if event := changed.receive(received("slice-1", "slice.finished")); event.Refusal != repository.RefusalAttemptInactive {
			t.Errorf("event = %+v, want it refused ATTEMPT_INACTIVE while the Attempt completes", event)
		}
	})
}

func TestSourceBudgetRefusesAnEventAsAnyEvent(t *testing.T) {
	t.Run("handing off", func(t *testing.T) {
		item := activeItem("source", "milestone", "dispatch")
		changed := newEngine(&item, sourceDefinition(t, "1", false))
		event := changed.receive(received("slice-1", "slice.finished"))
		handoff := item.Attempts[0].Handoff
		if event.Refusal != repository.RefusalBudgetExhausted || item.Attempts[0].State != repository.AttemptHumanHandoff || handoff == nil {
			t.Fatalf("event = %+v, Attempt = %+v, want it refused BUDGET_EXHAUSTED and the Attempt in Human Handoff", event, item.Attempts[0])
		}
		if handoff.Cause != repository.HandoffLimitExhausted || handoff.Event != event.ID || handoff.Stage != "dispatch" ||
			handoff.Activation != item.Attempts[0].Activations[0].ID || !strings.Contains(handoff.Detail, "from the Started Work Item Issue #2") {
			t.Errorf("Handoff = %+v, want LIMIT_EXHAUSTED of dispatch naming the event, the running activation, and the sender", handoff)
		}
		wantValid(t, item)
	})
	t.Run("routing", func(t *testing.T) {
		item := activeItem("source", "milestone", "dispatch")
		dispatched := &item.Attempts[0].Activations[0]
		dispatched.State, dispatched.Outcome, dispatched.OutcomeSummary, dispatched.OutcomeOperation = repository.ActivationEnded, "dispatched", "Done.", "operation-1"
		changed := newEngine(&item, sourceDefinition(t, "1", true))
		changed.receive(received("slice-1", "slice.finished"))
		activations := item.Attempts[0].Activations
		if item.Attempts[0].State != repository.AttemptActive || len(activations) != 2 || activations[1].Stage != "triage" ||
			activations[1].State != repository.ActivationActive {
			t.Errorf("Attempt = %+v, want on_limit_exhausted to start triage instead of a Human Handoff", item.Attempts[0])
		}
		wantValid(t, item)
	})
}

// endedOutcome records the declaration of outcome on the item's running
// activation, as the result's consumption does before end.
func endedOutcome(t *testing.T, item *repository.WorkItem, parsed definition.Definition, outcome string) {
	t.Helper()
	activation := &item.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = outcome, "Done.", "operation-1"
	stage, _ := parsed.Stage(activation.Stage)
	declared, found := stageOutcome(stage, outcome)
	if !found {
		t.Fatalf("no outcome %s", outcome)
	}
	declaration := definition.Declaration{Outcome: declared.Name, Kind: declared.Kind, EndsAttempt: declared.EndsAttempt}
	newEngine(item, parsed).end(0, &declaration, handoffEnding{})
}

func TestAnEndingOutcomeDeliversItsEventsAfterTheAttemptCompletes(t *testing.T) {
	item := activeItem("slice-1", "slice", "implement")
	endedOutcome(t, &item, senderDefinition(t), "implemented")
	var kinds []string
	for _, effect := range item.Effects {
		kinds = append(kinds, effect.Kind)
	}
	if want := []string{"github_comment", effectCompleteAttempt, effectDeliverEvent}; strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Errorf("effects = %q, want %q: the source reads the Attempt completed when the event wakes it", kinds, want)
	}
	sent := item.Events[len(item.Events)-1]
	if !sent.ToSource || sent.Name != "slice.finished" || sent.Activation != "" || sent.Refusal != "" || item.Effects[2].Value != sent.ID {
		t.Errorf("sent event = %+v, delivery = %+v, want slice.finished sent to the source and delivered under its ID", sent, item.Effects[2])
	}
	wantValid(t, item)
}

func TestHooksSendTheirEventsAndNeverSkipTheirDeliveries(t *testing.T) {
	t.Run("on_cancel", func(t *testing.T) {
		item := activeItem("slice-1", "slice", "implement")
		activation := item.Attempts[0].Activations[0].ID
		// A delivery queued before the closure still runs, as on_cancel's own.
		item.Events = []repository.Event{{ID: activation + ":wait.1:0", Attempt: 1, Name: "slice.asks", SourceActivation: activation, SourceStage: "implement", ToSource: true}}
		item.Effects = []repository.Effect{{ID: activation + ":wait.1:0", Attempt: 1, Activation: activation, Kind: effectDeliverEvent, Value: activation + ":wait.1:0", State: repository.EffectPending}}
		newEngine(&item, senderDefinition(t)).closeAttempt(reasonCancelled)
		if item.Effects[0].State != repository.EffectPending {
			t.Errorf("the earlier delivery = %+v, want it pending: the closure never skips a delivery", item.Effects[0])
		}
		var cancelled *repository.Event
		for index := range item.Events {
			if item.Events[index].Name == "slice.cancelled" {
				cancelled = &item.Events[index]
			}
		}
		if cancelled == nil || !cancelled.ToSource || !strings.Contains(string(cancelled.Payload), reasonCancelled) {
			t.Fatalf("events = %+v, want slice.cancelled sent to the source with its reason", item.Events)
		}
		wantValid(t, item)
	})
	t.Run("on_handoff", func(t *testing.T) {
		item := activeItem("slice-1", "slice", "implement")
		activation := item.Attempts[0].Activations[0].ID
		failed := activation + ":outcome:0"
		item.Events = []repository.Event{{ID: activation + ":wait.1:0", Attempt: 1, Name: "slice.asks", SourceActivation: activation, SourceStage: "implement", ToSource: true}}
		item.Effects = []repository.Effect{
			{ID: failed, Attempt: 1, Activation: activation, Kind: "github_comment", Value: "Hi.", State: repository.EffectFailed, LastError: "refused"},
			{ID: activation + ":wait.1:0", Attempt: 1, Activation: activation, Kind: effectDeliverEvent, Value: activation + ":wait.1:0", State: repository.EffectPending},
		}
		newEngine(&item, senderDefinition(t)).handOff(repository.Handoff{Cause: repository.HandoffEffectFailed, Activation: activation, Effect: failed, Detail: "The comment failed."}, nil)
		if item.Effects[1].State != repository.EffectPending {
			t.Errorf("the delivery after the failed effect = %+v, want it pending: a Human Handoff never skips a delivery", item.Effects[1])
		}
		last := item.Effects[len(item.Effects)-1]
		stopped := item.Events[len(item.Events)-1]
		if stopped.Name != "slice.stopped" || !stopped.ToSource || last.Kind != effectDeliverEvent || last.Value != stopped.ID || effectList(last) != listOnHandoff {
			t.Errorf("events = %+v, effects = %+v, want slice.stopped sent from on_handoff and its delivery queued", item.Events, item.Effects)
		}
		wantValid(t, item)
	})
}

func TestAClosedStartedWorkItemSendsWorkItemClosedOncePerClosure(t *testing.T) {
	item := activeItem("slice-1", "slice", "implement")
	changed := newEngine(&item, senderDefinition(t))
	changed.sendClosed()
	changed.sendClosed()
	var closed []string
	for _, event := range item.Events {
		if event.Name == definition.EventWorkItemClosed {
			closed = append(closed, event.ID)
		}
	}
	if len(closed) != 2 || closed[0] == closed[1] {
		t.Errorf("work_item.closed events = %q, want one per closure, each with its own ID", closed)
	}
	wantValid(t, item)
}

// A snapshot of a Definition stored before validation refused an event in
// an ending outcome (M7-Q38) still runs: the event is refused
// ATTEMPT_COMPLETED and starts nothing, as before.
func TestARestoredEndingOutcomeEventIsRefusedAttemptCompleted(t *testing.T) {
	valid := parsed(t, "x", `version: 1
stages:
  build:
    profile: developer
    instructions: Build.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      built:
        kind: done
        actions:
          - omnigrex_event: build.done
  check:
    profile: reviewer
    instructions: Check.
    inputs: [work_item]
    triggers:
      - omnigrex_event: build.done
    outcomes:
      checked:
        kind: done
        ends_attempt: true
`)
	snapshot, err := valid.Snapshot(strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	canonical := strings.Replace(string(snapshot.Canonical), `"built":{"actions":[{"omnigrex_event":"build.done"}],"ends_attempt":false`,
		`"built":{"actions":[{"omnigrex_event":"build.done"}],"ends_attempt":true`, 1)
	if canonical == string(snapshot.Canonical) {
		t.Fatalf("the fixture changes nothing: %s", snapshot.Canonical)
	}
	digest := sha256.Sum256([]byte(canonical))
	restored, err := definition.Restore(hex.EncodeToString(digest[:]), []byte(canonical))
	if err != nil {
		t.Fatalf("restore the earlier Definition: %v", err)
	}
	item := activeItem("item", "x", "build")
	endedOutcome(t, &item, restored, "built")
	if event := item.Events[0]; event.Refusal != repository.RefusalAttemptCompleted || event.Activation != "" {
		t.Errorf("event = %+v, want it refused ATTEMPT_COMPLETED", event)
	}
	wantValid(t, item)
}
