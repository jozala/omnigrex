package configurabletarget_test

// M8 slice S4, fix round 3: commands before the first agent Turn of a Work
// Item, an equal action beside the end of its Change Proposal, and what the
// reviews found untested.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// answered does what and returns the one comment with which Omnigrex answers it
// on the Issue number, without its marker.
func (run *actionRun) answered(number int, what string, do func()) string {
	run.t.Helper()
	before := len(omnigrexCommentsOn(run.t, run.Run, number))
	do()
	run.Step()
	answers := omnigrexCommentsOn(run.t, run.Run, number)[before:]
	if len(answers) != 1 {
		run.t.Fatalf("Omnigrex answered %s with %q, want one comment", what, answers)
	}
	text, _, _ := strings.Cut(answers[0], "\n\n<!-- ")
	return text
}

// waitsForItsFirstTurn is actionsWorkflow with a comment on the start of look.
func waitsForItsFirstTurn(t *testing.T) map[string]string {
	t.Helper()
	return workflowFile(v4Replace(t, actionsWorkflow, "    instructions: Look at the Work Item.\n", "    instructions: Look at the Work Item.\n    on_start:\n      - github_comment: Development starts.\n"))
}

// beginWaiting begins the work on an Issue, whose number it returns, up to the
// failure of the comment on the start of its first Stage, so that its first Turn
// waits for the retry.
func (run *actionRun) beginWaiting() int {
	run.t.Helper()
	number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
	hits := run.failsOnce(http.MethodPost, fmt.Sprintf("/issues/%d/comments", number), "Development starts.")
	run.AddLabel(run.bob, number, bindingLabelX)
	run.Step()
	if waiting := run.submissions(); hits() != 1 || len(waiting) != 1 || waiting[0].State != repository.EffectPending || waiting[0].Tries != 0 {
		run.t.Fatalf("after %d failed comments the submissions are %+v, want the first Turn never tried", hits(), waiting)
	}
	return number
}

// wantSteered checks that the first Turn was given the steering text as A1.
func (run *actionRun) wantSteered(text string) {
	run.t.Helper()
	first := onlyPrompt(run.t, profilePrompts(run.Run, baseline.Developer), 0, "Developer")
	if !strings.Contains(first, "- Human input A1") || !strings.Contains(first, text) {
		run.t.Errorf("the prompt of the first Turn lacks the steering A1 with %q:\n%s", text, first)
	}
}

// command-before-the-first-turn (UI-Q11, Q12): the first Turn waits for the
// retry of a comment. The commands on the Issue act then, as the query says and
// as the actions in Omnigrex do: polish is queued, the steering reaches the
// first Turn, and an unknown command is answered.
func TestACommandBeforeTheFirstTurnActs(t *testing.T) {
	t.Parallel()
	const steering = "Keep it to one line."
	actionScenario(t, "command-before-the-first-turn", waitsForItsFirstTurn(t), func(t *testing.T, run *actionRun) {
		number := run.beginWaiting()
		if polish, steer := run.seen("polish"), run.input(configurabletarget.ActionSteer); !polish.Admissible || !steer.Admissible {
			t.Fatalf("the query returns %+v and %+v before the first Turn, want both admissible", polish, steer)
		}

		run.Comment(run.bob, number, "/omnigrex polish")
		run.Step()
		if queued := activationsOf(run.attempts()[0], "polish"); len(queued) != 1 {
			t.Errorf("activations of polish = %+v, want the one that the command asked for", queued)
		}
		if answer := run.answered(number, "the steering", func() { run.Comment(run.bob, number, "/omnigrex steer\n"+steering) }); answer != "Thanks, queued as A1 for the agent to consider." {
			t.Errorf("Omnigrex answered the steering with %q, want it queued as A1", answer)
		}
		if answer := run.answered(number, "an unknown command", func() { run.Comment(run.bob, number, "/omnigrex publish") }); !strings.Contains(answer, "`/omnigrex polish`") {
			t.Errorf("Omnigrex answered an unknown command with %q, want the list of the actions", answer)
		}
		if turns := len(run.Effects().Admissions); turns != 0 {
			t.Fatalf("%d Turns started before the retry, want none", turns)
		}

		run.Script(baseline.Developer, scriptedagent.AssessInput("Bob wants one line."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.looks()
		run.starts("the retry", func() {}, "look", "polish")
		run.wantSteered(steering)
	})
}

// steering-before-the-first-turn (UI-Q12): ala steers in Omnigrex while the
// first Turn waits, before anybody wrote on the Issue. The Turn gets it.
func TestSteeringBeforeTheFirstTurnReachesIt(t *testing.T) {
	t.Parallel()
	const steering = "Keep it to one line."
	actionScenario(t, "steering-before-the-first-turn", waitsForItsFirstTurn(t), func(t *testing.T, run *actionRun) {
		run.beginWaiting()
		run.accepted(configurabletarget.HumanAction{Kind: configurabletarget.ActionSteer, Text: steering, By: ala, Key: "steer-1"}, ala)
		run.wantEntry("steering", ala, "")
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala wants one line."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("the retry", func() {}, "look")
		run.wantSteered(steering)
	})
}

// command-beside-first-checks (UI-Q11, Q12): the first Stage of Attempt 2 is the
// checks Stage that was resumed, so no agent ran in it. The declared action is
// queued behind the checks, and the steering is refused on the Issue for the
// reason of the query.
func TestACommandBesideTheFirstChecksIsAnswered(t *testing.T) {
	t.Parallel()
	actionScenario(t, "command-beside-first-checks", workflowFile(gatedWorkflow), func(t *testing.T, run *actionRun) {
		number := run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		run.timesOut(1)
		run.accepted(clicked("resume", ala, run.seen("resume").Key, ""), ala)
		run.Step()
		run.inState(2, repository.AttemptActive)
		if activations := run.attempts()[1].Activations; len(activations) != 1 || activations[0].Stage != "ci" || activations[0].Checks == nil {
			t.Fatalf("activations = %+v, want ci waiting for its checks", activations)
		}

		steer := run.input(configurabletarget.ActionSteer)
		const waiting = "Not queued: the current Stage waits for the CI checks of the Change Proposal and runs no agent, so no agent would read this. Please send it again once the next Stage starts."
		if steer.Admissible || steer.Reason != waiting {
			t.Errorf("the query returns %+v beside the checks, want steer inadmissible because %q", steer, waiting)
		}
		if answer := run.answered(number, "the steering", func() { run.Comment(run.bob, number, "/omnigrex steer\nKeep it to one line.") }); answer != steer.Reason {
			t.Errorf("Omnigrex answered the steering with %q, want the reason of the query, %q", answer, steer.Reason)
		}
		run.Comment(run.bob, number, "/omnigrex polish")
		run.Step()
		if queued := activationsOf(run.attempts()[1], "polish"); len(queued) != 1 {
			t.Errorf("activations of polish = %+v, want the one that the command asked for", queued)
		}
	})
}

// command-without-a-work-item (decision 0055): a command on an Issue that has
// no Work Item does nothing and gets no answer.
func TestACommandWithoutAWorkItemIsIgnored(t *testing.T) {
	t.Parallel()
	actionScenario(t, "command-without-a-work-item", actionFiles(), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		other := run.OpenIssue(run.bob, "Another greeting", "Nobody works on this.")
		run.starts("the commands", func() {
			run.Comment(run.bob, other, "/omnigrex polish")
			run.Comment(run.bob, other, "/omnigrex steer\nKeep it to one line.")
		})
		if answers := omnigrexCommentsOn(t, run.Run, other); len(answers) != 0 {
			t.Errorf("Omnigrex answered %q, want nothing", answers)
		}
	})
}

// equal-actions-beside-a-closed-change-proposal (UI-Q12): ala and jan act with
// one key on a Stage that needs the Change Proposal. While jan's action reads
// it, ala's is accepted and bob closes the Change Proposal. Jan gets the first
// result, with ala, instead of a refusal.
func TestAnEqualActionBesideTheEndOfTheChangeProposalReturnsTheFirstResult(t *testing.T) {
	t.Parallel()
	workflow := strings.ReplaceAll(actionsWorkflow, "    inputs: [work_item]\n    max_activations_per_attempt: 9\n", "    inputs: [change_proposal]\n    max_activations_per_attempt: 9\n")
	workflow = v4Replace(t, workflow, "      - github_label: "+polishActionLabel+"\n      - github_label", "      - github_label")
	actionScenario(t, "equal-actions-beside-a-closed-change-proposal", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		pull, key, raced := run.proposal(), run.seen("polish").Key, false
		run.looks()
		run.GitHub().BeforeCall(http.MethodGet, fmt.Sprintf("/repos/%s/%s/pulls/%d", scenario.Owner, scenario.Repository, pull), func() {
			run.accepted(clicked("polish", ala, key, ""), ala)
			run.ClosePullRequest(run.bob, pull)
			raced = true
		})
		run.accepted(clicked("polish", jan, key, ""), ala)
		if !raced {
			t.Fatal("ala's action was not accepted while jan's read the Change Proposal")
		}
		run.wantEntry(entryHumanAction, ala, "polish")
		if entries := run.entriesOf(entryHumanAction, jan); len(entries) != 0 {
			t.Errorf("entries by jan = %+v, want none", entries)
		}
		// An action of its own is refused now, without a person.
		if result := run.act(clicked("polish", jan, "another-key", "")); result.Accepted || !strings.Contains(result.Reason, "no open Change Proposal") || result.By != (configurabletarget.Person{}) {
			t.Errorf("a new action after the closure = %+v, want it refused without a person", result)
		}
	})
}

// failedRead fails the next read of a Work Item after a save, once armed.
type failedRead struct {
	repository.WorkItems
	armed, saved bool
	failures     int
}

func (items *failedRead) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	saved, err := items.WorkItems.Save(ctx, item)
	items.saved = items.armed && err == nil
	return saved, err
}

func (items *failedRead) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	if items.saved {
		items.armed, items.saved = false, false
		items.failures++
		return repository.WorkItem{}, errors.New("the store is away")
	}
	return items.WorkItems.Get(ctx, id)
}

// action-whose-effects-wait (UI-Q12): the store saves ala's action and fails
// before its effects run. The action is accepted, and the effect worker starts
// its Stage.
func TestAnActionIsAcceptedThoughItsEffectsWait(t *testing.T) {
	t.Parallel()
	items := &failedRead{}
	run := faultyActions(t, actionFiles(), func(repositories *repository.Repositories) {
		items.WorkItems = repositories.WorkItems
		repositories.WorkItems = items
	})
	run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
	key := run.seen("polish").Key
	run.looks()
	run.starts("polish", func() {
		items.armed = true
		run.accepted(clicked("polish", ala, key, ""), ala)
		if items.failures != 1 {
			t.Fatalf("%d reads failed, want the one after the save", items.failures)
		}
	}, "polish")
	run.wantEntry(entryHumanAction, ala, "polish")
}

// refusal-of-another-workflow: bob adds the label of a Workflow that
// does not exist to the reopened Issue of a Work Item of another Workflow. The
// refusal names the Workflow that he asked for, and his label is taken off again,
// since the Work Item never ran that Workflow (M8 plan section 2.6).
func TestTheRefusalOfAnotherWorkflowNamesIt(t *testing.T) {
	t.Parallel()
	actionScenario(t, "refusal-of-another-workflow", actionFiles(), func(t *testing.T, run *actionRun) {
		number := run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		dormant(run.Run, run.bob, number, bindingLabelX)
		answer := run.answered(number, "the label of the Workflow y", func() { run.AddLabel(run.bob, number, "omnigrex:workflow:y") })
		if want := "Omnigrex did not bind this Issue to Workflow `y` and removed the label `omnigrex:workflow:y`: the default branch at " + run.GitHub().DefaultBranchHead() + " defines no Workflow `y` under .omnigrex/workflows."; answer != want {
			t.Errorf("Omnigrex answered %q, want %q", answer, want)
		}
		if labels := labelsOn(run.Run, number); slices.Contains(labels, "omnigrex:workflow:y") || !slices.Contains(labels, bindingLabelX) {
			t.Errorf("Issue labels = %q, want the binding label of the Workflow x without that of y", labels)
		}
		run.inState(1, repository.AttemptCancelled)
	})
}
