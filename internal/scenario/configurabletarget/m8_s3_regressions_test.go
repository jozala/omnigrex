package configurabletarget_test

// M8 slice S3, scenarios of what its reviews found: closing while GitHub is
// down, what a mirrored question shows, and a Linked Issue whose Work Item
// nobody started.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// closing-waits-for-nothing (UI-Q41): on_cancel acts on the Change Proposal,
// which only GitHub knows while the Work Item has recorded none. Ann closes the
// Work Item while GitHub answers nothing about Pull Requests, and that succeeds
// at once. When GitHub is back, the action looks for the Change Proposal, finds
// none, and is skipped, and the next one runs.
func TestClosingWaitsForNoAnswerOfGitHub(t *testing.T) {
	t.Parallel()
	const left = "Omnigrex left this Issue."
	workflow := strings.Replace(kindsWorkflow, "stages:\n", "on_cancel:\n  - github_label_add: work:ready\n    on: change_proposal\n  - github_comment: "+left+"\nstages:\n", 1)
	mirrorScenario(t, "closing-waits-for-nothing", workflowFile(workflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked for the language."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: strings.TrimSuffix(issuesPath, "issues") + "pulls", Status: http.StatusServiceUnavailable})

		run.must(run.core.Close(t.Context(), ann, "W-1"))
		if item := run.item(1); !item.Closed || run.attemptState() != repository.AttemptCancelled {
			t.Errorf("W-1 is closed: %t with an Attempt that is %s, want Ann's closing to succeed without GitHub", item.Closed, run.attemptState())
		}
		run.Step()
		if _, effect := effectOf(t, run.item(1), "github_label_add", cpReadyLabel); effect.State != repository.EffectPending || effect.LastError == "" {
			t.Errorf("the action on the Change Proposal is %+v during the outage, want it to be tried again", effect)
		}
		end()
		run.AdvanceClock(time.Hour)
		run.Step()
		settle(run.Run)
		if _, effect := effectOf(t, run.item(1), "github_label_add", cpReadyLabel); effect.State != repository.EffectSkipped {
			t.Errorf("the action on the Change Proposal is %+v, want it SKIPPED without one", effect)
		}
		wantComments(t, run.mirrored(number), holds(baseline.Question), didBy(ann, "closed"), holds(left))
	})
}

// an-unknown-change-proposal-ends-an-action (UI-Q41, Q42): the same, but GitHub
// never answers. The action fails for good after its tries, and the next one
// runs.
func TestAnActionWhoseChangeProposalStaysUnknownFails(t *testing.T) {
	t.Parallel()
	const left = "Omnigrex left this Issue."
	workflow := strings.Replace(kindsWorkflow, "stages:\n", "on_cancel:\n  - github_label_add: work:ready\n    on: change_proposal\n  - github_comment: "+left+"\nstages:\n", 1)
	mirrorScenario(t, "an-unknown-change-proposal-ends-an-action", workflowFile(workflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked for the language."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: strings.TrimSuffix(issuesPath, "issues") + "pulls", Status: http.StatusServiceUnavailable})
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		for range 8 {
			run.Step()
			run.AdvanceClock(3 * time.Hour)
		}
		settle(run.Run)
		if _, effect := effectOf(t, run.item(1), "github_label_add", cpReadyLabel); effect.State != repository.EffectFailed || effect.Tries != 8 || effect.ChangeProposal != nil {
			t.Errorf("the action on the Change Proposal is %+v, want it FAILED after 8 tries without one", effect)
		}
		wantComments(t, run.mirrored(number), holds(baseline.Question), didBy(ann, "closed"), holds(left))
	})
}

// a-question-shows-no-secret (UI-Q17, Q43): the Developer asks a question that
// names the credential of the model provider. The Issue shows the question
// signed by the Developer, without the credential.
func TestAMirroredQuestionIsRedactedAndSigned(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "a-question-shows-no-secret", workflowFile(kindsWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer,
			scriptedagent.Ask("key", "May I use the key "+scenario.ProviderAPIKey+"?"), scriptedagent.Finish("waiting", "Asked for the key."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		comments := run.mirrored(number)
		wantComments(t, comments, holds("May I use the key ", "`"+baseline.Developer+"` [Developer]"))
		if shown := strings.Join(comments, "\n"); strings.Contains(shown, scenario.ProviderAPIKey) {
			t.Errorf("the Issue shows the credential of the model provider: %s", shown)
		}
	})
}

// a-work-item-that-nobody-started (UI-Q15): Ann linked her Work Item, which
// runs no Workflow, to an Issue. A label, a command, an unknown command, an
// answer, and omnigrex:run on it start nothing, and Omnigrex goes on. The
// comments are entries like any other.
func TestNothingStartsAWorkItemThatNobodyStarted(t *testing.T) {
	t.Parallel()
	commands := []string{"/omnigrex polish\nMake it shine.", "/omnigrex nonsense", "/omnigrex answer R1\nIn Polish.", "/omnigrex amend\nIn Polish.", "/omnigrex steer\nIn Polish."}
	mirrorScenario(t, "a-work-item-that-nobody-started", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Greeting?", "We never greet anyone.")
		run.storeUnlinked()
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.Step()
		settle(run.Run)

		for _, label := range []string{againLabel, legacyStartLabel} {
			run.AddLabel(run.alice, number, label)
			run.Step()
		}
		for _, command := range commands {
			run.commented(run.alice, number, command)
			run.Step()
		}
		settle(run.Run)
		if item := run.item(1); len(item.Attempts) != 0 || item.Closed || len(admittedStages(run.Run)) != 0 {
			t.Errorf("W-1 has %d Attempts and is closed: %t, with the Stages %q, want nothing started", len(item.Attempts), item.Closed, admittedStages(run.Run))
		}
		for _, command := range commands {
			if count := countEntries(run.conversation(), command); count != 1 {
				t.Errorf("entries of %q = %d, want one", command, count)
			}
		}
	})
}

// a-poll-takes-the-closure-in (UI-Q41): bob closes the Issue while a
// github_merge Stage waits for GitHub, so the next poll of that Stage, and not
// the webhook, ends W-1. Bob reopens the Issue, and W-1 is reopened with it, so
// Omnigrex knew that the Issue was closed.
func TestAnIssueClosedDuringAMergeCanBeReopened(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "a-poll-takes-the-closure-in", workflowFile(mergeWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		scriptProposal(run.Run)
		approveWith(run.Run, setMergeability(run.Run, "unknown"))
		run.bind(run.GitHub(), number, bindingLabelX)
		run.Step()
		run.must(run.GitHub().CloseIssue(run.bob, number))
		settle(run.Run)
		if !run.item(1).Closed || run.attemptState() != repository.AttemptCancelled {
			t.Fatalf("W-1 is closed: %t with an Attempt that is %s, want the poll to end it", run.item(1).Closed, run.attemptState())
		}
		run.must(run.GitHub().ReopenIssue(run.bob, number))
		run.Step()
		settle(run.Run)
		if state := run.issue(number).State; state != "open" || run.item(1).Closed {
			t.Errorf("after bob's reopening the Issue is %s and W-1 closed: %t, want both open", state, run.item(1).Closed)
		}
		if states := run.setStates(number); len(states) != 0 {
			t.Errorf("Omnigrex set the Issue to %q, want it to leave the state to GitHub", states)
		}
	})
}

// each-handoff-tells-its-own-cause (UI-Q33, Q41): the Developer stops for a
// human twice while GitHub takes no comment. When it is back, the Issue shows
// one notice for each Human Handoff, with its own cause.
func TestEachHandoffNoticeTellsItsOwnCause(t *testing.T) {
	t.Parallel()
	causes := []string{"The licence needs a decision.", "The language needs a decision."}
	mirrorScenario(t, "each-handoff-tells-its-own-cause", workflowFile(kindsWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPost, Path: issuePathOf(number) + "/comments", Status: http.StatusServiceUnavailable})
		for index, cause := range causes {
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, cause))
			label := bindingLabelX
			if index != 0 {
				label = legacyStartLabel
			}
			run.AddLabel(run.alice, number, label)
			run.Step()
		}
		if attempts := run.item(1).Attempts; len(attempts) != len(causes) {
			t.Fatalf("Attempts = %d, want %d", len(attempts), len(causes))
		}
		end()
		run.AdvanceClock(time.Hour)
		run.Step()
		settle(run.Run)
		var notices []string
		for _, comment := range run.mirrored(number) {
			if strings.Contains(comment, "needs a human") {
				notices = append(notices, comment)
			}
		}
		wantComments(t, notices, holds(causes[0]), holds(causes[1]))
		if len(notices) == len(causes) && (strings.Contains(notices[0], causes[1]) || strings.Contains(notices[1], causes[0])) {
			t.Errorf("notices = %q, want each with its own cause alone", notices)
		}
	})
}

// a-secret-on-the-issue-is-replaced (UI-Q5, Q43): alice writes the credential of
// the model provider into the description on GitHub. Ann extends the text in
// Omnigrex, and the Issue shows it without the credential. Then nothing is left
// to mirror, and no failure shows.
func TestAnEditInOmnigrexReplacesASecretOnTheIssue(t *testing.T) {
	t.Parallel()
	const title, withKey = "Add a greeting", "Greet with the key " + scenario.ProviderAPIKey + "."
	mirrorScenario(t, "a-secret-on-the-issue-is-replaced", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, title, "Greet new contributors.")
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.AdvanceClock(time.Minute)
		run.EditIssueBody(run.alice, number, withKey)
		run.Step()
		run.AdvanceClock(time.Minute)

		run.must(run.core.EditTexts(t.Context(), ann, "W-1", title, withKey+" In Polish."))
		run.Step()
		settle(run.Run)
		body := run.issue(number).Body
		if strings.Contains(body, scenario.ProviderAPIKey) || !strings.HasPrefix(body, "Greet with the key ") || !strings.Contains(body, " In Polish.") {
			t.Errorf("the Issue shows %q, want Ann's text without the credential", body)
		}
		if failure := run.mirroringFailure(); failure != "" {
			t.Errorf("the mirroring failed: %s", failure)
		}
		run.wantTextRevisions(0, []string{"alice: " + title}, []string{"alice: Greet new contributors.", "alice: " + withKey, "Ann Nowak: " + withKey + " In Polish."})
	})
}

// an-overwritten-edit-is-kept (UI-Q5): bob's edit of the description comes to
// Omnigrex only after Omnigrex wrote another one over it, which is the plan of a
// Workflow, or Ann's text, whose Work Item alice renamed meanwhile. Either way
// bob's text is a revision, before the one that replaced it.
func TestAnEditThatOmnigrexReplacedUnseenIsARevision(t *testing.T) {
	t.Parallel()
	const title, description, byAnn, byBob, plan = "Add a greeting", "Greet new contributors.", "Greet them in Polish.", "Greet them in one line.", "# Plan\n\nWrite the greeting."
	mirrorScenario(t, "an-overwritten-edit-is-kept by a Workflow", workflowFile(describingWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, title, description)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned it.", plan))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.editedBefore(number, byBob)
		descriptions := run.storedWorkItems()[0].Descriptions
		for index := range descriptions {
			if descriptions[index].Author.Kind == configurabletarget.PersonOmnigrex {
				descriptions[index].Author.Name = "Omnigrex"
			}
		}
		wantRevisions(t, "description", descriptions, "alice: "+description, "Omnigrex: "+plan, "bob: "+byBob, "Omnigrex: "+plan)
	})
	mirrorScenario(t, "an-overwritten-edit-is-kept after a rename", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, title, description)
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(number), Status: http.StatusServiceUnavailable})
		run.must(run.core.EditTexts(t.Context(), ann, "W-1", title, byAnn))
		run.Step()
		run.AdvanceClock(time.Minute)
		run.must(run.GitHub().EditIssueTitle(run.alice, number, "Say hello"))
		run.Step()
		end()
		run.AdvanceClock(time.Hour)
		run.Step()
		settle(run.Run)
		run.wantTexts(number, "Say hello", byAnn)

		run.editedBefore(number, byBob)
		run.wantTexts(number, "Say hello", byAnn)
		run.wantTextRevisions(0, []string{"alice: " + title, "alice: Say hello"}, []string{"alice: " + description, "Ann Nowak: " + byAnn, "bob: " + byBob, "Ann Nowak: " + byAnn})
	})
}

// editedBefore delivers the event of an edit in which bob gave the Issue number
// the description text a minute before its last change, which replaced it.
func (run *mirrorRun) editedBefore(number int, text string) {
	run.t.Helper()
	var event struct {
		Issue        map[string]any `json:"issue"`
		Repository   any            `json:"repository"`
		Installation any            `json:"installation"`
		Sender       any            `json:"sender"`
		Action       string         `json:"action"`
		Changes      any            `json:"changes"`
	}
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event == "issues" {
			run.must(json.Unmarshal(delivery.Payload, &event))
		}
	}
	event.Issue["body"], event.Issue["updated_at"] = text, run.issue(number).UpdatedAt.Add(-time.Minute)
	event.Sender = map[string]any{"id": run.bob.ID, "login": run.bob.Login, "type": "User"}
	event.Action, event.Changes = "edited", map[string]any{"body": map[string]any{"from": "Something else."}}
	payload, err := json.Marshal(event)
	run.must(err)
	if status := run.Deliver(fakegithub.Delivery{ID: "d0000000-0000-4000-8000-00000000fffe", Event: "issues", Action: "edited", Payload: payload}); status != http.StatusAccepted {
		run.t.Fatalf("the delivery of bob's edit was answered with %d", status)
	}
	run.Step()
	settle(run.Run)
}
