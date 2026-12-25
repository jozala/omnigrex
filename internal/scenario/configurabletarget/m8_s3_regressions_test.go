package configurabletarget_test

// M8 slice S3, scenarios of what its reviews found: closing while GitHub is
// down, what a mirrored question shows, and a Linked Issue whose Work Item
// nobody started; and what the Human Actions of slice S4 show on the Issue.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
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
// which only GitHub knows while the Work Item has recorded none. Ann answers the
// agent's question and closes the Work Item while GitHub answers nothing about
// Pull Requests, and both succeed at once, without a request to GitHub. When
// GitHub is back, the action looks for the Change Proposal, finds none, and is
// skipped, and the next one runs.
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

		asked := len(run.GitHub().Requests())
		run.twice(configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, By: ann, Key: "answer-1", Target: "R1", Text: "In Polish."})
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		if requests := run.GitHub().Requests()[asked:]; len(requests) != 0 {
			t.Errorf("Ann's answer and closing asked GitHub %+v, want nothing", requests)
		}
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
		wantComments(t, run.mirrored(number), holds(baseline.Question), saidBy(ann, "In Polish.", ""), didBy(ann, "closed"), holds(left))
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
// comments are entries like any other. In Omnigrex a comment and the start of the
// Workflow are the Human Actions (UI-Q29), and resuming and steering are refused
// with the reason of the query.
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

		actions, err := run.core.Available(t.Context(), "W-1")
		run.must(err)
		if len(actions) != 8 || actions[0].Kind != configurabletarget.ActionStart || !actions[0].Admissible {
			t.Fatalf("the query returns %+v, want the start of the Workflow and the seven other built-in actions", actions)
		}
		for _, action := range actions[1:] {
			if action.Kind == "close" || action.Kind == "reopen" {
				if action.Admissible != (action.Kind == "close") {
					t.Errorf("the query returns %+v, want an open Work Item to be closable and not reopenable", action)
				}
				continue
			}
			if action.Admissible != (action.Kind == configurabletarget.ActionComment) {
				t.Errorf("the query returns %+v, want of these a comment alone admissible", action)
			}
			result, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: action.Kind, Text: "Greet in Polish.", By: ann, Key: "key-1"})
			if run.must(err); result.Accepted != action.Admissible || result.Reason != action.Reason {
				t.Errorf("%s = %+v, want what the query says: %+v", action.Kind, result, action)
			}
		}
		settle(run.Run)
		wantComments(t, run.mirrored(number), saidBy(ann, "Greet in Polish.", ""))
	})
}

// twice submits action, and then a person who is not its By submits the same
// key with another text, which changes nothing and returns the first result.
func (run *mirrorRun) twice(action configurabletarget.HumanAction) {
	run.t.Helper()
	first, repeated := action.By, action
	repeated.By, repeated.Text = carl, "Never mind."
	if first == carl {
		repeated.By = ann
	}
	for _, submitted := range []configurabletarget.HumanAction{action, repeated} {
		result, err := run.core.Act(run.t.Context(), "W-1", submitted)
		if run.must(err); result != (configurabletarget.ActionResult{Accepted: true, By: first}) {
			run.t.Errorf("%s by %s = %+v, want it accepted as an action of %s", submitted.Kind, submitted.By.Name, result, first.Name)
		}
	}
}

// keyOf is the key that the query returns for the action name of kind.
func (run *mirrorRun) keyOf(kind configurabletarget.ActionKind, name string) string {
	run.t.Helper()
	actions, err := run.core.Available(run.t.Context(), "W-1")
	run.must(err)
	for _, action := range actions {
		if action.Kind == kind && action.Name == name && action.Admissible {
			return action.Key
		}
	}
	run.t.Fatalf("the actions %+v hold no admissible %s %s", actions, kind, name)
	return ""
}

// human-actions-appear-once (UI-Q10, Q12, Q17, Q33): Ann comments, answers the
// agent's question, amends her answer, and steers, all under one key, and runs
// a declared action; Carl resumes the Human Handoff with a note; Ann edits the
// texts and closes W-1, and Carl reopens it. Each submission is repeated by the
// other of them at once, and again when it is on the Issue, and GitHub loses the
// response to Ann's first comment. The Issue shows each once, in the order of the
// conversation, under the name of who acted first.
func TestHumanActionsAppearOnTheLinkedIssueOnce(t *testing.T) {
	t.Parallel()
	const (
		remark, answer = "The greeting is for the website.", "In Polish."
		amended, steer = "In Polish and in English.", "Keep it to one line."
		polish, note   = "Make it shine.", "Call the file welcome.txt."
		stopped        = "The wording needs a decision."
	)
	mirrorScenario(t, "human-actions-appear-once", actionFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		messages := []configurabletarget.HumanAction{
			{Kind: configurabletarget.ActionComment, Text: remark, By: ann, Key: "key-1"},
			{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: answer, By: ann, Key: "key-1"},
			{Kind: configurabletarget.ActionAmend, Target: "A1", Text: amended, By: ann, Key: "key-1"},
			{Kind: configurabletarget.ActionSteer, Text: steer, By: ann, Key: "key-1"},
		}
		lost := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: issuePathOf(number) + "/comments", Body: ann.Name, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		})
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ann chose the languages."), scriptedagent.Finish("looked", "Looked at the greeting."))
		for _, message := range messages {
			run.twice(message)
		}
		settle(run.Run)
		if lost() != 1 {
			t.Errorf("GitHub lost the response to %d comments of Ann's, want one", lost())
		}

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, stopped))
		declared := configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "polish", Text: polish, By: ann, Key: run.keyOf(configurabletarget.ActionDeclared, "polish")}
		run.twice(declared)
		settle(run.Run)
		run.Script(baseline.Developer, scriptedagent.Finish("looked", "Polished the greeting."))
		resume := configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, Text: note, By: carl, Key: run.keyOf(configurabletarget.ActionResume, "")}
		run.twice(resume)
		settle(run.Run)
		operations := []configurabletarget.HumanAction{
			{Kind: configurabletarget.ActionEdit, Target: "Greet them", Text: "Greet everybody.", By: ann, Key: "key-1"},
			{Kind: configurabletarget.ActionClose, By: ann, Key: "key-1"},
			{Kind: configurabletarget.ActionReopen, By: carl, Key: "key-1"},
		}
		for _, operation := range operations {
			run.twice(operation)
			run.Step()
			settle(run.Run)
		}
		run.must(run.core.EditTexts(t.Context(), carl, "W-1", "Greet them", "Greet nobody."))
		slices.Reverse(operations) // so nothing undoes a closing that acts again
		for _, action := range slices.Concat(messages, []configurabletarget.HumanAction{declared, resume}, operations) {
			run.twice(action)
		}
		run.Step()
		settle(run.Run)
		if issue, item := run.issue(number), run.item(1); item.Closed || issue.State != "open" || len(item.Texts) != 3 || !strings.HasPrefix(issue.Body, "Greet nobody.") {
			t.Errorf("W-1 is closed: %t with %d revisions and the Issue is %+v, want both open with Carl's text", item.Closed, len(item.Texts), issue)
		}

		wantComments(t, run.mirrored(number), holds("Which language?"),
			saidBy(ann, remark, ""), saidBy(ann, answer, ""), saidBy(ann, amended, ""), saidBy(ann, steer, ""),
			didBy(ann, "polish with the text:\n"+strings.ToLower(polish)), holds(stopped), didBy(carl, "resumed"), saidBy(carl, note, ""), didBy(ann, "closed"), didBy(carl, "reopened"))
		if stages := admittedStages(run.Run); len(stages) != 4 {
			t.Errorf("the Turns ran the Stages %q, want look twice and polish twice", stages)
		}
	})
}

// linking-is-repeated (UI-Q12, Q15): Ann asks for an Issue, or links one, and
// the click arrives again from Carl, at once and when W-1 has its Issue. It
// returns that Ann did it, and W-1 keeps the one Issue that she gave it.
func TestARepeatedLinkingLinksOnce(t *testing.T) {
	t.Parallel()
	for _, kind := range []configurabletarget.ActionKind{configurabletarget.ActionCreateIssue, configurabletarget.ActionLinkIssue} {
		mirrorScenario(t, "linking-is-repeated/"+strings.ReplaceAll(string(kind), " ", "-"), conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
			linking := configurabletarget.HumanAction{Kind: kind, By: ann, Key: "key-1"}
			if kind == configurabletarget.ActionLinkIssue {
				linking.Target = strconv.Itoa(run.openIssueAfter(run.GitHub(), 1, "Greeting?", "We never greet anyone."))
			}
			run.storeUnlinked()
			run.twice(linking)
			run.Step()
			settle(run.Run)
			linked, entries := run.item(1).Issue, len(run.conversation())
			run.twice(linking)
			run.Step()
			settle(run.Run)
			if item := run.item(1); linked.ID == 0 || item.Issue != linked || len(run.conversation()) != entries {
				t.Errorf("the repeat changed W-1 from the Issue %+v with %d entries to %+v with %d", linked, entries, item.Issue, len(run.conversation()))
			}
			mirrored := 0
			for _, issue := range run.GitHub().Projection().Issues {
				if strings.Contains(run.issue(issue.Number).Body, unlinkedDescription) {
					mirrored++
				}
			}
			if mirrored != 1 {
				t.Errorf("%d Issues show the description of W-1, want one", mirrored)
			}
		})
	}
}

// atOnce submits the operation kind on target eight times at once under one key,
// half of them by Ann and half by Carl, each with a text of their own. All
// return the same result: one of the two did it.
func (run *mirrorRun) atOnce(kind configurabletarget.ActionKind, target string) {
	run.t.Helper()
	people := []configurabletarget.Person{ann, carl}
	results, errs := make([]configurabletarget.ActionResult, 8), make([]error, 8)
	start := make(chan struct{})
	var submissions sync.WaitGroup
	for index := range results {
		submissions.Go(func() {
			person := people[index%len(people)]
			<-start
			results[index], errs[index] = run.core.Act(run.t.Context(), "W-1", configurabletarget.HumanAction{Kind: kind, Target: target, Text: "By " + person.Name + ".", By: person, Key: "key-1"})
		})
	}
	close(start)
	submissions.Wait()
	run.must(errors.Join(errs...))
	for _, result := range results {
		if !result.Accepted || result != results[0] || !slices.Contains(people, result.By) {
			run.t.Fatalf("%s submitted at once under one key = %+v, want all accepted as the action of one person", kind, results)
		}
	}
}

// acted counts the human actions of W-1 whose entry says text.
func (run *mirrorRun) acted(text string) int {
	run.t.Helper()
	return len(slices.DeleteFunc(run.actions(), func(action string) bool { return !strings.Contains(action, text) }))
}

// operations-at-once (UI-Q12): an edit, a closing, a reopening, and either way
// to a Linked Issue arrive several times truly at once under one key, from two
// people. Each acts once, for the one whom every submission is told.
func TestOperationsSubmittedAtOnceActOnce(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "operations-at-once", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.atOnce(configurabletarget.ActionEdit, "Greet them")
		run.atOnce(configurabletarget.ActionClose, "")
		run.atOnce(configurabletarget.ActionReopen, "")
		run.Step()
		settle(run.Run)
		if item := run.item(1); len(item.Texts) != 2 || item.Closed || run.issue(number).State != "open" {
			t.Errorf("W-1 has %d revisions and is closed: %t, want one edit and it open again on both sides", len(item.Texts), item.Closed)
		}
		if closed, reopened := run.acted("Closed the Work Item."), run.acted("Reopened the Work Item."); closed != 1 || reopened != 1 {
			t.Errorf("the conversation holds %d closings and %d reopenings, want one of each", closed, reopened)
		}
	})
	for _, kind := range []configurabletarget.ActionKind{configurabletarget.ActionCreateIssue, configurabletarget.ActionLinkIssue} {
		mirrorScenario(t, "operations-at-once/"+strings.ReplaceAll(string(kind), " ", "-"), conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
			target := ""
			if kind == configurabletarget.ActionLinkIssue {
				target = strconv.Itoa(run.openIssueAfter(run.GitHub(), 0, "Greeting?", "We never greet anyone."))
			}
			run.storeUnlinked()
			run.atOnce(kind, target)
			run.Step()
			settle(run.Run)
			if issues := run.GitHub().Projection().Issues; len(issues) != 1 || run.item(1).Issue.Number != int64(issues[0].Number) || run.acted("Linked") != 1 {
				t.Errorf("Issues = %+v, and W-1 is linked to %+v by %d actions, want one Issue by one", issues, run.item(1).Issue, run.acted("Linked"))
			}
		})
	}
}

// linking-a-taken-issue-tells-why (UI-Q15, Q27): a person reads why W-2 cannot be
// linked to the Issue of W-1.
func TestLinkingATakenIssueTellsWhy(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "linking-a-taken-issue-tells-why", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		taken := run.openIssueAfter(run.GitHub(), 0, "Say hello", "Say it to everyone.")
		run.look()
		run.bind(run.GitHub(), taken, bindingLabelX)
		settle(run.Run)
		run.storeUnlinked()
		want := fmt.Sprintf("Issue #%d belongs to another Work Item.", taken)
		if err := run.core.LinkIssue(t.Context(), ann, "W-2", taken); err == nil || err.Error() != want {
			t.Errorf("linking W-2 to the Issue of W-1 = %v, want it refused: %s", err, want)
		}
	})
}

// human-actions-before-the-first-turn (UI-Q6, Q33): a comment of bob's opens the
// Work Item's collaboration while its first Turn waits, and bob and Ann steer,
// each on their side. The Issue shows the one answer to bob's steering, whose
// comments are not posted again, and Ann's once, and each is one entry.
func TestActionsBeforeTheFirstTurnAppearOnce(t *testing.T) {
	t.Parallel()
	const remark, byAnn, byBob = "I would like that too.", "Keep it to one line.", "/omnigrex steer\nMention the licence."
	mirrorScenario(t, "human-actions-before-the-first-turn", waitsForItsFirstTurn(t), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuePathOf(number) + "/comments", Body: "Development starts.", Status: http.StatusBadGateway, Times: 1})
		run.AddLabel(run.bob, number, bindingLabelX)
		run.Step()
		run.commented(run.bob, number, remark)
		run.Step()
		run.commented(run.bob, number, byBob)
		run.Step()
		run.twice(configurabletarget.HumanAction{Kind: configurabletarget.ActionSteer, Text: byAnn, By: ann, Key: "key-1"})
		run.Step()
		if turns := len(run.Effects().Admissions); turns != 0 {
			t.Fatalf("%d Turns started before the retry, want none", turns)
		}
		run.Script(baseline.Developer, scriptedagent.AssessInput("They want one line with the licence."), scriptedagent.Finish("looked", "Looked at the greeting."))
		settle(run.Run)

		wantComments(t, run.mirrored(number), holds("queued as A1"), saidBy(ann, byAnn, ""), holds("Development starts."))
		steerings := 0
		for _, entry := range run.conversation() {
			if entry.Kind == "steering" {
				steerings++
			}
		}
		if remarks := countEntries(run.conversation(), remark); steerings != 2 || remarks != 1 {
			t.Errorf("the conversation holds %d steerings and bob's remark %d times, want Ann's and bob's, and one: %+v", steerings, remarks, run.conversation())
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

// a-reopening-outlives-the-closed-issue (UI-Q41): Ann closes W-1 and reopens it
// while GitHub refuses every change of the Issue, which so stays closed. Work
// that she starts runs to its end all the same: a github_merge Stage does not
// take the closed Issue for a closing, also once the reopening was given up, and
// neither does the binding label of bob. The Issue is reopened with the next
// write that GitHub takes. The Workflow keeps W-1 open after the merge.
func TestAReopeningThatWaitsKeepsTheWorkGoing(t *testing.T) {
	t.Parallel()
	for name, givenUp := range map[string]bool{"a-reopening-outlives-the-closed-issue": false, "a-reopening-that-was-given-up": true} {
		mirrorScenario(t, name, workflowFile(keptOpen(mergeWorkflow)), "", func(t *testing.T, run *mirrorRun) {
			number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
			scriptProposal(run.Run)
			approveWith(run.Run, setMergeability(run.Run, "unknown"))
			run.bind(run.GitHub(), number, bindingLabelX)
			run.must(run.core.Close(t.Context(), ann, "W-1"))
			settle(run.Run)
			end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(number), Status: http.StatusServiceUnavailable})
			run.must(run.core.Reopen(t.Context(), ann, "W-1"))
			if givenUp {
				for range 8 {
					run.Step()
					run.AdvanceClock(3 * time.Hour)
				}
				if failure, err := run.core.MirroringFailure(t.Context(), "W-1"); err != nil || failure == "" {
					t.Fatalf("the failure of the reopening = %q, %v, want one", failure, err)
				}
			}

			run.Script(baseline.Developer, scriptedagent.PublishChanges("Greets everybody."), scriptedagent.Finish(baseline.OutcomePublished, "Greeted everybody."))
			approveWith(run.Run, setMergeability(run.Run, "unknown"))
			result, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{
				Kind: configurabletarget.ActionResume, By: ann, Key: run.keyOf(configurabletarget.ActionResume, ""),
			})
			if run.must(err); !result.Accepted {
				t.Fatalf("the resume was refused: %s", result.Reason)
			}
			run.Step()
			run.AdvanceClock(mergePollInterval)
			run.Step()
			if item := run.item(1); item.Closed || run.attemptState() != repository.AttemptActive {
				t.Fatalf("W-1 is closed: %t with an Attempt that is %s, want the merge to wait for GitHub", item.Closed, run.attemptState())
			}
			run.must(run.GitHub().SetMergeability(pullRequest, "clean"))
			run.AdvanceClock(mergePollInterval)
			run.Step()
			settle(run.Run)
			if item := run.item(1); item.Closed || run.attemptState() != repository.AttemptCompleted || !projectedPull(t, run.Run).Merged {
				t.Errorf("W-1 is closed: %t with an Attempt that is %s, want the Change Proposal merged and W-1 open", item.Closed, run.attemptState())
			}
			end()
			if givenUp {
				run.must(run.core.EditTexts(t.Context(), ann, "W-1", "Add a greeting", "Greet everybody."))
			}
			run.AdvanceClock(3 * time.Hour)
			run.Step()
			settle(run.Run)
			if state := run.issue(number).State; state != "open" || run.item(1).Closed {
				t.Errorf("the Issue is %s and W-1 closed: %t, want both open", state, run.item(1).Closed)
			}
		})
	}
	mirrorScenario(t, "a-binding-after-a-reopening", workflowFile(kindsWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
		run.bind(run.GitHub(), number, bindingLabelX)
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		settle(run.Run)
		run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(number), Status: http.StatusServiceUnavailable})
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The language needs a decision."))
		run.RemoveLabel(run.bob, number, bindingLabelX)
		run.AddLabel(run.bob, number, bindingLabelX)
		run.Step()
		if attempts := run.item(1).Attempts; len(attempts) != 2 {
			t.Errorf("Attempts = %d, want a second one by bob's label", len(attempts))
		}
	})
}

// a-late-repeat-closes-nothing (UI-Q12): Ann closes W-1, Carl reopens it and
// resumes the work, and Ann's click arrives again. It returns that Ann closed
// W-1, which stays open with Carl's Attempt, and the conversation holds each act
// once.
func TestALateRepeatOfAClosingChangesNothing(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "a-late-repeat-closes-nothing", workflowFile(kindsWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		waits := []scriptedagent.Intent{scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked for the language.")}
		run.Script(baseline.Developer, waits...)
		run.bind(run.GitHub(), number, bindingLabelX)
		closing := configurabletarget.HumanAction{Kind: configurabletarget.ActionClose, By: ann, Key: "close-1"}
		run.twice(closing)
		run.twice(configurabletarget.HumanAction{Kind: configurabletarget.ActionReopen, By: carl, Key: "reopen-1"})
		run.Script(baseline.Developer, waits...)
		run.twice(configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: carl, Key: run.keyOf(configurabletarget.ActionResume, "")})
		run.twice(closing)
		run.Step()
		settle(run.Run)
		if item := run.item(1); item.Closed || run.attemptState() != repository.AttemptActive || run.issue(number).State != "open" {
			t.Errorf("W-1 is closed: %t with an Attempt that is %s, want Carl's work to go on", item.Closed, run.attemptState())
		}
		wantComments(t, run.mirrored(number), holds(baseline.Question), didBy(ann, "closed"), didBy(carl, "reopened"), didBy(carl, "resumed"), holds(baseline.Question))
	})
}

// a-resume-waits-for-github (decision 0106): Ann resumes the work while GitHub's
// reads fail. Her click fails and changes nothing, and under the same key it
// starts the Attempt once GitHub answers.
func TestAResumeIsRepeatedOnceGitHubAnswers(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "a-resume-waits-for-github", workflowFile(kindsWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		waits := []scriptedagent.Intent{scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked for the language.")}
		run.Script(baseline.Developer, waits...)
		run.bind(run.GitHub(), number, bindingLabelX)
		run.twice(configurabletarget.HumanAction{Kind: configurabletarget.ActionClose, By: ann, Key: "close-1"})
		run.twice(configurabletarget.HumanAction{Kind: configurabletarget.ActionReopen, By: ann, Key: "reopen-1"})
		settle(run.Run)
		resume := configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: ann, Key: run.keyOf(configurabletarget.ActionResume, "")}
		before, entries := run.item(1), len(run.conversation())
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: strings.TrimSuffix(issuesPath, "issues") + "commits/main", Status: http.StatusServiceUnavailable})
		if result, err := run.core.Act(t.Context(), "W-1", resume); err == nil {
			t.Errorf("a resume while GitHub's reads fail = %+v, want a failure", result)
		}
		if after := run.item(1); !reflect.DeepEqual(after, before) || len(run.conversation()) != entries {
			t.Errorf("the failed resume changed W-1 to %+v, want %+v", after, before)
		}
		end()
		run.Script(baseline.Developer, waits...)
		run.twice(resume)
		settle(run.Run)
		if attempts := run.item(1).Attempts; len(attempts) != 2 || run.attemptState() != repository.AttemptActive {
			t.Errorf("Attempts = %d, the last %s, want a second one that is active", len(attempts), run.attemptState())
		}
		wantComments(t, run.mirrored(number), holds(baseline.Question), didBy(ann, "closed"), didBy(ann, "reopened"), didBy(ann, "resumed"), holds(baseline.Question))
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
