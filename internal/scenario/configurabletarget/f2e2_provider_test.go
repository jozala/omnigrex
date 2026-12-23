package configurabletarget_test

// Phase-two slice F2e-2 (plan sections 3.5, 3.8, 3.14; Q14, Q16, Q29): the
// GitHub provider behind the core's neutral contracts, on the composed
// memory target (configurabletarget.Compose).
//
//   - The provider's intake decodes a human's label, /omnigrex command,
//     review, and push deliveries into neutral triggers for the core
//     (integration.Trigger): the delivery identity, the trigger kind and the
//     value a Definition subscribes to, the bound revision of a review or a
//     push, and the actor's permission, which the core resolves once the
//     trigger matched (F2e-2 r2). Events of Omnigrex's own Apps
//     never reach the core (Q16), and the actor policy stays the core's: a
//     reader's command reaches it with the permission read, and starts
//     nothing.
//   - The provider runs label and comment actions on the Work Item's Issue
//     idempotently under the key the core gives (Q14): a label is added or
//     removed only when the Issue needs it, and a comment carries the
//     Omnigrex marker of its Work Item and key and is posted once per key.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// relabeledDelivery is the delivery ID under which deliverAsUser delivers an
// App's label again as a User's.
const relabeledDelivery = "d0000000-0000-4000-8000-999999999999"

// providerTriggers is a development Stage that opens the Change Proposal
// and leaves the Attempt active, and a followup Stage that every human
// trigger kind activates and that finishes with a done outcome.
const providerTriggers = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  followup:
    profile: developer
    instructions: Follow up on what a maintainer asked for.
    inputs: [work_item]
    max_activations_per_attempt: 10
    triggers:
      - github_label: work:notes
      - omnigrex_action: notes
        description: Runs notes.
      - github_pull_request_review: changes_requested
      - github_push: change_proposal
    outcomes:
      finished:
        kind: done
`

// triggerSpy wraps the core that the provider's intake delivers to and
// records every trigger it receives, and the permission level the core
// resolved for each delivery, if it resolved one.
type triggerSpy struct {
	integration.Core

	mutex    sync.Mutex
	received []integration.Trigger
	resolved map[string]string
}

func (spy *triggerSpy) Receive(ctx context.Context, trigger integration.Trigger) error {
	spy.mutex.Lock()
	spy.received = append(spy.received, trigger)
	spy.mutex.Unlock()
	if trigger.Permission != nil {
		trigger.Permission = recordedPermission{Permission: trigger.Permission, spy: spy, delivery: trigger.Delivery}
	}
	return spy.Core.Receive(ctx, trigger)
}

// recordedPermission records the level the core resolved for a delivery.
type recordedPermission struct {
	integration.Permission
	spy      *triggerSpy
	delivery string
}

func (permission recordedPermission) Resolve(ctx context.Context) (string, error) {
	level, err := permission.Permission.Resolve(ctx)
	if err == nil {
		permission.spy.mutex.Lock()
		if permission.spy.resolved == nil {
			permission.spy.resolved = map[string]string{}
		}
		permission.spy.resolved[permission.delivery] = level
		permission.spy.mutex.Unlock()
	}
	return level, err
}

// permission returns the level the core resolved for a delivery, or "".
func (spy *triggerSpy) permission(delivery string) string {
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	return spy.resolved[delivery]
}

// of returns the triggers received for a delivery.
func (spy *triggerSpy) of(delivery string) []integration.Trigger {
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	var triggers []integration.Trigger
	for _, trigger := range spy.received {
		if trigger.Delivery == delivery {
			triggers = append(triggers, trigger)
		}
	}
	return triggers
}

func (spy *triggerSpy) all() []integration.Trigger {
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	return slices.Clone(spy.received)
}

// lastDelivery returns the ID of the latest delivery of event and action.
func lastDelivery(t *testing.T, run *scenario.Run, event, action string) string {
	t.Helper()
	deliveries := run.GitHub().Deliveries()
	for index := len(deliveries) - 1; index >= 0; index-- {
		if deliveries[index].Event == event && (action == "" || deliveries[index].Action == action) {
			return deliveries[index].ID
		}
	}
	t.Fatalf("no %s.%s delivery", event, action)
	return ""
}

// senderOf returns the login of a delivery's sender.
func senderOf(t *testing.T, delivery fakegithub.Delivery) string {
	t.Helper()
	var payload struct {
		Sender struct {
			Login string `json:"login"`
		} `json:"sender"`
	}
	if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
		t.Fatalf("decode delivery %s: %v", delivery.ID, err)
	}
	return payload.Sender.Login
}

// wantTrigger checks that the core received exactly one trigger for a
// delivery, with kind and value, that it resolved the actor's permission to
// permission, and, unless revision is empty, the bound revision.
func wantTrigger(t *testing.T, spy *triggerSpy, what, delivery, kind, value, permission, revision string) {
	t.Helper()
	triggers := spy.of(delivery)
	if len(triggers) != 1 {
		t.Errorf("%s: the core received %+v for delivery %s, want one trigger", what, triggers, delivery)
		return
	}
	trigger, resolved := triggers[0], spy.permission(delivery)
	if trigger.Kind != kind || trigger.Value != value || resolved != permission {
		t.Errorf("%s: trigger %s %q by the resolved permission %q, want %s %q by %q", what, trigger.Kind, trigger.Value, resolved, kind, value, permission)
	}
	if revision != "" && trigger.Revision != revision {
		t.Errorf("%s: trigger revision %q, want %q", what, trigger.Revision, revision)
	}
}

func TestTheProviderDecodesHumanDeliveriesIntoNeutralTriggers(t *testing.T) {
	t.Parallel()
	spy := &triggerSpy{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.WrapCore = func(core integration.Core) integration.Core {
			spy.Core = core
			return spy
		}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(providerTriggers))
	reader := run.User("rob", fakegithub.Read)
	for _, app := range []string{scenario.DeveloperApp, scenario.ReviewerApp} {
		if err := run.GitHub().AddAppCollaborator(app, fakegithub.Write); err != nil {
			t.Fatal(err)
		}
	}
	scriptProposal(run)
	for range 4 {
		run.Script(baseline.Developer, scriptedagent.Finish("finished", "Followed up on the maintainer's request."))
	}
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)

	run.AddLabel(maintainer, issue, notesLabel)
	run.Step()
	settle(run)
	label := lastDelivery(t, run, "issues", "labeled")

	run.Comment(maintainer, issue, "/omnigrex notes")
	run.Step()
	settle(run)
	command := lastDelivery(t, run, "issue_comment", "created")

	run.Comment(reader, issue, "/omnigrex notes")
	run.Step()
	settle(run)
	readerCommand := lastDelivery(t, run, "issue_comment", "created")

	reviewed := proposalHead(t, run)
	run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
	run.Step()
	settle(run)
	review := lastDelivery(t, run, "pull_request_review", "submitted")

	pushed := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
	run.Step()
	settle(run)
	push := lastDelivery(t, run, "push", "")

	addLabelAsApp(t, run, scenario.DeveloperApp, issue, notesLabel)
	// The fake reports an App's events with the sender type Bot, which no
	// trigger has; the same label reported with the type User reaches the
	// provider's filter of the Omnigrex Apps' logins (Q16).
	deliverAsUser(t, run, notesLabel)
	if err := reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewRequestChanges, "Please use English."); err != nil {
		t.Fatalf("review as the Reviewer App: %v", err)
	}
	run.Step()
	settle(run)

	wantTrigger(t, spy, "a maintainer's label", label, githubprovider.TriggerLabel, notesLabel, "write", "")
	wantTrigger(t, spy, "a maintainer's command", command, definition.TriggerAction, "notes", "write", "")
	wantTrigger(t, spy, "a reader's command", readerCommand, definition.TriggerAction, "notes", "read", "")
	wantTrigger(t, spy, "a maintainer's review", review, githubprovider.TriggerReview, githubprovider.ReviewStateChangesRequested, "write", reviewed)
	wantTrigger(t, spy, "a maintainer's push", push, githubprovider.TriggerPush, githubprovider.PushChangeProposal, "write", pushed)

	apps := []string{developerBot, reviewerBot}
	for _, delivery := range run.GitHub().Deliveries() {
		if slices.Contains(apps, senderOf(t, delivery)) {
			if triggers := spy.of(delivery.ID); len(triggers) != 0 {
				t.Errorf("the %s.%s delivery %s of an Omnigrex App reached the core as %+v, want it filtered out (Q16)", delivery.Event, delivery.Action, delivery.ID, triggers)
			}
		}
	}
	if triggers := spy.of(relabeledDelivery); len(triggers) != 0 {
		t.Errorf("the Developer App's label reported as a User's reached the core as %+v, want it filtered out by the App's login (Q16)", triggers)
	}
	for _, trigger := range spy.all() {
		if trigger.Kind == githubprovider.TriggerLabel && strings.HasPrefix(trigger.Value, "omnigrex:workflow:") {
			t.Errorf("the binding label reached the core as the github_label trigger %+v", trigger)
		}
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "followup", "followup", "followup", "followup"}) {
		t.Errorf("admitted Stages = %q, want development, then followup for the maintainer's label, command, review, and push", stages)
	}
}

func TestTheProviderRunsActionsIdempotentlyUnderTheirKey(t *testing.T) {
	t.Parallel()
	var provider integration.Provider
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.WrapProvider = func(composed integration.Provider) integration.Provider {
			provider = composed
			return composed
		}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(walkingSkeleton))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	item := composed.items.workItem(t)
	reference := integration.WorkItemReference{ID: item.ID, Number: item.Number, Repository: item.Repository, Issue: item.Issue}
	act := func(key, kind, value string) {
		t.Helper()
		if _, err := provider.Act(t.Context(), integration.ActionRequest{Key: key, WorkItem: reference, Kind: kind, Value: value}); err != nil {
			t.Fatalf("Act(%s %s %q) error = %v", key, kind, value, err)
		}
	}

	before := len(run.Effects().Mutations)
	act("f2e2-label", githubprovider.ActionLabelAdd, "work:manual")
	act("f2e2-label", githubprovider.ActionLabelAdd, "work:manual")
	act("f2e2-comment", githubprovider.ActionComment, "A manual note.")
	act("f2e2-comment", githubprovider.ActionComment, "A manual note.")
	act("f2e2-other", githubprovider.ActionComment, "A manual note.")
	act("f2e2-remove", githubprovider.ActionLabelRemove, "work:manual")
	act("f2e2-remove", githubprovider.ActionLabelRemove, "work:manual")

	got := omnigrexMutations(scenario.Effects{Mutations: run.Effects().Mutations[before:]})
	want := []string{labelAddition("work:manual"), report, report, removal("work:manual")}
	if !slices.Equal(got, want) {
		t.Errorf("Omnigrex mutations of the actions:\n  %s\nwant, in order:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	var operations []string
	for _, comment := range issueComments(t, run) {
		if comment.User.Login != developerBot || !strings.Contains(comment.Body, "A manual note.") {
			continue
		}
		for _, marker := range githubapi.ParseMarkers(comment.Body) {
			if marker.WorkflowID != item.ID {
				t.Errorf("comment marker %+v, want the Work Item %s", marker, item.ID)
			}
			operations = append(operations, marker.OperationID)
		}
	}
	if slices.Sort(operations); !slices.Equal(operations, []string{"f2e2-comment", "f2e2-other"}) {
		t.Errorf("comment marker operations = %q, want one comment per key", operations)
	}
	if labels := issueLabelsOf(run); slices.Contains(labels, "work:manual") {
		t.Errorf("Issue labels = %q, want work:manual removed", labels)
	}
}
