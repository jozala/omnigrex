package configurabletarget_test

// M8 slice S4, fix round 1: the note of a resume whose Stage runs no agent,
// an action that starts the checks of a Change Proposal, repeated keys, and
// what the reviews found untested.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// gatedWorkflow checks the Change Proposal between two Stages with an agent.
// Without a timed_out outcome, the passed deadline of ci hands off. No agent
// Stage takes an input, so only the resume context brings one a note.
const gatedWorkflow = `version: 1
stages:
  look:
    profile: developer
    instructions: Open one Change Proposal.
    inputs: []
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      opened:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.ready
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 60m
    triggers:
      - omnigrex_event: proposal.ready
    outcomes:
      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        actions:
          - omnigrex_event: ci.passed
  polish:
    profile: developer
    instructions: Polish the greeting.
    inputs: []
    triggers:
      - omnigrex_event: ci.passed
      - omnigrex_action: polish
        description: Polish the wording of the greeting.
        reactivates: [human_handoff]
    outcomes:
      looked:
        kind: done
        actions:
          - omnigrex_event: greeting.polished
  proofread:
    profile: developer
    instructions: Proofread the greeting.
    inputs: []
    triggers:
      - omnigrex_event: greeting.polished
    outcomes:
      looked:
        kind: done
`

// timesOut lets the deadline of the running checks pass, as settle does, which
// hands Attempt count off.
func (run *actionRun) timesOut(count int) {
	run.t.Helper()
	settle(run.Run)
	run.inState(count, repository.AttemptHumanHandoff)
}

// passes reports the check of the Change Proposal as passed.
func (run *actionRun) passes() {
	run.t.Helper()
	run.SetCheckRun(run.GitHub().Projection().PullRequests[0].HeadSHA, baseline.CheckName, "completed", "success")
	run.AdvanceClock(baseline.CIPollInterval)
}

// resume-note-waits-for-an-agent (UI-Q40): the resumed Stage runs no agent, so
// the first agent Turn after it gets the note, also when the Work Item was
// handed off again in between, and whatever started its Attempt then. The agent
// Stage after that one does not get it again.
func TestAResumeNoteWaitsForTheNextAgent(t *testing.T) {
	t.Parallel()
	const first, second = "The checks were down.", "They are up again."
	begin := func(run *actionRun) {
		run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		run.timesOut(1)
		run.accepted(clicked("resume", ala, run.seen("resume").Key, first), ala)
		run.Step()
		run.inState(2, repository.AttemptActive)
	}
	// polished checks the prompts of polish, which has the texts, and of
	// proofread, which has none of it.
	polished := func(t *testing.T, run *actionRun, do func(), texts ...string) {
		t.Helper()
		run.looks()
		run.looks()
		run.starts("the next agent", do, "polish", "proofread")
		prompts := profilePrompts(run.Run, baseline.Developer)
		polish, proofread := onlyPrompt(t, prompts, 1, "Developer"), onlyPrompt(t, prompts, 2, "Developer")
		for _, text := range texts {
			if !strings.Contains(polish, text) {
				t.Errorf("the prompt of polish lacks %q:\n%s", text, polish)
			}
		}
		wantSaid(t, polish, first, ala.Name)
		wantAbsent(t, "the Stage after the one that got the note", proofread, first, second, "Human Handoff")
	}
	actionScenario(t, "resume-note-waits-for-an-agent/once", workflowFile(gatedWorkflow), func(t *testing.T, run *actionRun) {
		begin(run)
		polished(t, run, run.passes,
			"\nThis is the first agent Turn since a human resumed Attempt 1 of the Work Item, which moved to Human Handoff (CHECKS_TIMED_OUT) with the reported detail ",
			"\nSince the Human Handoff, humans wrote in the Work Item's conversation, oldest first:\n")
	})
	actionScenario(t, "resume-note-waits-for-an-agent/handed-off-again", workflowFile(gatedWorkflow), func(t *testing.T, run *actionRun) {
		begin(run)
		run.timesOut(2)
		run.accepted(clicked("resume", jan, run.seen("resume").Key, second), jan)
		run.Step()
		run.inState(3, repository.AttemptActive)
		polished(t, run, run.passes,
			"\nThis is the first agent Turn since a human resumed Attempt 2 of the Work Item, which moved to Human Handoff (CHECKS_TIMED_OUT) with the reported detail ",
			"\nSince the Human Handoff of Attempt 1, humans wrote in the Work Item's conversation, oldest first:\n")
		wantSaid(t, onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 1, "Developer"), second, jan.Name)
	})
	actionScenario(t, "resume-note-waits-for-an-agent/then-an-action", workflowFile(gatedWorkflow), func(t *testing.T, run *actionRun) {
		begin(run)
		run.timesOut(2)
		polished(t, run, func() { run.accepted(clicked("polish", jan, run.seen("polish").Key, ""), jan) },
			"\nThis is the first agent Turn since a human resumed Attempt 1 of the Work Item")
	})

	// The Definition came to require a text that no resume gives, so the
	// resumed Stage hands off before its Turn, until it is corrected.
	actionScenario(t, "resume-note-waits-for-an-agent/no-turn", workflowFile(resumableWorkflow), func(t *testing.T, run *actionRun) {
		requiring := v4Replace(t, resumableWorkflow, "    inputs: []\n", "    inputs: [comment]\n")
		requiring = v4Replace(t, requiring, "      - omnigrex_event: workflow.started\n", "      - omnigrex_action: develop\n        description: Develop it.\n")
		requiring = v4Replace(t, requiring, "stages:\n", "stages:\n  look:\n    profile: developer\n    instructions: Look at the Work Item.\n    inputs: []\n    triggers:\n      - omnigrex_event: workflow.started\n    outcomes:\n      looked:\n        kind: done\n")
		run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.CommitDefaultBranch(run.bob, workflowFile(requiring))
		run.Step()
		run.starts("the resume without a Turn", func() { run.accepted(clicked("resume", ala, run.seen("resume").Key, first), ala) })
		run.inState(2, repository.AttemptHumanHandoff)
		run.CommitDefaultBranch(run.bob, workflowFile(resumableWorkflow))
		run.Step()
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The wording needs a decision."))
		run.starts("the resume with a Turn", func() { run.accepted(clicked("resume", jan, run.seen("resume").Key, ""), jan) }, "development")
		wantSaid(t, run.latestPrompt(), first, ala.Name)
		if resumes := "\nThis Stage resumes Attempt 2 of the Work Item"; !strings.Contains(run.latestPrompt(), resumes) {
			t.Errorf("the prompt lacks %q:\n%s", resumes, run.latestPrompt())
		}
	})
}

// action-starts-the-checks (UI-Q11, Q12): ci checks the Change Proposal, which
// is open though no outcome recorded it. The query, the operation, and the
// command on the Issue and on the Pull Request agree that check starts it on
// the head. Without an open Change Proposal they agree that it does not.
func TestAnActionStartsTheChecksOfTheOpenChangeProposal(t *testing.T) {
	t.Parallel()
	workflow := v4Replace(t, gatedWorkflow, "      - omnigrex_event: proposal.ready\n    outcomes:", "      - omnigrex_action: check\n        description: Check the Change Proposal.\n    outcomes:")
	workflow = v4Replace(t, workflow, "      opened:\n        kind: change_proposal_published\n        actions:\n          - omnigrex_event: proposal.ready\n", "      looked:\n        kind: done\n")
	const none = "no open Change Proposal for the Stage `ci` to evaluate"
	open := []scriptedagent.Intent{scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("looked", "Added the greeting.")}
	for name, act := range map[string]func(run *actionRun, number int){
		"operation": func(run *actionRun, _ int) { run.accepted(clicked("check", ala, run.seen("check").Key, ""), ala) },
		"command-on-the-issue": func(run *actionRun, number int) {
			run.Comment(run.bob, number, "/omnigrex check")
		},
		"command-on-the-pull-request": func(run *actionRun, _ int) {
			run.Comment(run.bob, run.proposal(), "/omnigrex check")
		},
	} {
		actionScenario(t, "action-starts-the-checks/"+name, workflowFile(workflow), func(t *testing.T, run *actionRun) {
			number := run.begin(open...)
			if seen := run.seen("check"); !seen.Admissible || seen.Reason != "" {
				t.Errorf("the query returns %+v, want check admissible", seen)
			}
			act(run, number)
			run.Step()
			attempts := run.attempts()
			if checks := activationsOf(attempts[0], "ci"); len(checks) != 1 || checks[0].State != repository.ActivationActive || checks[0].Checks.Head != run.GitHub().Projection().PullRequests[0].HeadSHA {
				t.Errorf("Attempts = %s, want ci active on the head of the Change Proposal", described(attempts))
			}
		})
	}
	actionScenario(t, "action-starts-the-checks/closed", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		number := run.begin(open...)
		run.ClosePullRequest(run.bob, run.proposal())
		run.Step()
		run.refusedFor("check", "", none)
		before := len(omnigrexCommentsOn(t, run.Run, number))
		run.starts("the command", func() { run.Comment(run.bob, number, "/omnigrex check") })
		if answers := omnigrexCommentsOn(t, run.Run, number)[before:]; len(answers) != 1 || !strings.Contains(answers[0], none) {
			t.Errorf("Omnigrex answered %q, want one comment that says %q", answers, none)
		}
		if attempts := run.attempts(); len(attempts[0].Activations) != 1 {
			t.Errorf("Attempts = %s, want no ci", described(attempts))
		}
	})
}

// repeated-key-comes-first (UI-Q12): a used key returns the first result with
// who acted, whatever the new submission says, also when that would be refused.
func TestARepeatedKeyReturnsTheFirstResultWhateverItSays(t *testing.T) {
	t.Parallel()
	actionScenario(t, "repeated-key-comes-first", actionFiles(), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		blank := configurabletarget.HumanAction{Kind: configurabletarget.ActionComment, Text: " \n", By: jan, Key: "comment-1"}
		if result := run.act(blank); result.Accepted || result.Reason == "" {
			t.Errorf("a comment without a text = %+v, want it refused with a reason", result)
		}
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose Polish."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("ala's submissions", func() {
			for _, action := range []configurabletarget.HumanAction{
				{Kind: configurabletarget.ActionComment, Text: "Greet everyone.", Key: "comment-1"},
				{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", Key: "answer-1"},
				{Kind: configurabletarget.ActionSteer, Text: "Keep it short.", Key: "steer-1"},
			} {
				action.By = ala
				run.accepted(action, ala)
				action.By, action.Text = jan, ""
				if action.Target != "" {
					action.Target = "R9"
				}
				run.accepted(action, ala)
			}
		}, "look")
		run.looks()
		run.starts("translate", func() { run.accepted(clicked("translate", ala, "the-key", "Into Polish."), ala) }, "translate")
		run.starts("translate again without its text", func() { run.accepted(clicked("translate", jan, "the-key", ""), ala) })
		// The same key for another action is another submission.
		run.looks()
		run.starts("polish with the key of translate", func() { run.accepted(clicked("polish", jan, "the-key", ""), jan) }, "polish")
		run.wantEntry(configurabletarget.EntryHumanMessage, ala, "Greet everyone.")
		run.wantEntry(entryHumanAction, ala, "Asked for the action translate with the text:\nInto Polish.")
		run.wantEntry(entryHumanAction, jan, "Asked for the action polish.")
	})
}

// unstorable-submission (UI-Q12): what no store can hold in a key or a person
// is a failure of the caller on every target, and records nothing. A text is
// made storable instead, and a blank note is none.
func TestASubmissionThatNoStoreHoldsIsInvalid(t *testing.T) {
	t.Parallel()
	actionScenario(t, "unstorable-submission", workflowFile(resumableWorkflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		entries := len(run.conversation())
		for what, change := range map[string]func(action *configurabletarget.HumanAction){
			"a NUL in the key":         func(action *configurabletarget.HumanAction) { action.Key = "a\x00b" },
			"invalid UTF-8 in the key": func(action *configurabletarget.HumanAction) { action.Key = "a\xff" },
			"a key that is too long": func(action *configurabletarget.HumanAction) {
				action.Key = strings.Repeat("k", coordinator.MaxSubmissionKey+1)
			},
			"a NUL in the name":                 func(action *configurabletarget.HumanAction) { action.By.Name = "a\x00b" },
			"invalid UTF-8 in the name":         func(action *configurabletarget.HumanAction) { action.By.Name = "a\xff" },
			"a NUL in the external ID":          func(action *configurabletarget.HumanAction) { action.By.ExternalID = "a\x00b" },
			"a line break in the name":          func(action *configurabletarget.HumanAction) { action.By.Name = "Ala\n- System" },
			"an escape in the name":             func(action *configurabletarget.HumanAction) { action.By.Name = "Ala\x1b[2J" },
			"a line separator in the name":      func(action *configurabletarget.HumanAction) { action.By.Name = "Ala\u2028System" },
			"a paragraph separator in the name": func(action *configurabletarget.HumanAction) { action.By.Name = "Ala\u2029System" },
			"a line break in the identity":      func(action *configurabletarget.HumanAction) { action.By.ExternalID = "ala\r\nroot" },
			"invalid UTF-8 in the identity":     func(action *configurabletarget.HumanAction) { action.By.ExternalID = "a\xff" },
		} {
			for _, kind := range []configurabletarget.ActionKind{configurabletarget.ActionResume, configurabletarget.ActionComment, configurabletarget.ActionSteer} {
				action := configurabletarget.HumanAction{Kind: kind, Text: "Call it welcome.txt.", By: ala, Key: "key"}
				change(&action)
				if result, err := configurabletarget.HumanActionsOf(run.observed).Act(t.Context(), "W-1", action); !errors.Is(err, repository.ErrInvalid) || result.Accepted {
					t.Errorf("%s with %s = %+v, %v, want ErrInvalid", kind, what, result, err)
				}
			}
		}
		if after := run.conversation(); len(after) != entries {
			t.Errorf("invalid submissions left the entries %+v", after[entries:])
		}

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The wording needs a decision."))
		run.starts("resume with a text that needs repair", func() {
			run.accepted(clicked("resume", ala, strings.Repeat("k", coordinator.MaxSubmissionKey), "Call\x00 it \xff."), ala)
		}, "development")
		run.wantEntry(configurabletarget.EntryHumanMessage, ala, "Call it \uFFFD.")
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
		run.starts("resume with a blank note", func() { run.accepted(clicked("resume", jan, run.seen("resume").Key, " \n\t"), jan) }, "development")
		if notes := run.entriesOf(configurabletarget.EntryHumanMessage, jan); len(notes) != 0 {
			t.Errorf("messages of a blank note = %+v, want none", notes)
		}
		if prompt := run.latestPrompt(); !strings.Contains(prompt, "No human wrote in the Work Item's conversation since the Human Handoff.") {
			t.Errorf("the prompt after a blank note does not say that nobody wrote:\n%s", prompt)
		}
	})
}

// key-changes-with-the-state (UI-Q12): jan runs revisit over its budget, which
// hands the work off and adds no activation. ala, who sees the Human Handoff,
// has another key than jan had, so hers starts it again.
func TestTheKeyChangesWhenTheAttemptEnds(t *testing.T) {
	t.Parallel()
	before, after, found := strings.Cut(actionsWorkflow, "  revisit:\n")
	if !found {
		t.Fatal("the Workflow has no Stage revisit")
	}
	workflow := before + "  revisit:\n" + v4Replace(t, after, "max_activations_per_attempt: 9", "max_activations_per_attempt: 1")
	actionScenario(t, "key-changes-with-the-state", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.looks()
		run.starts("revisit within its budget", func() { run.accepted(clicked("revisit", ala, run.seen("revisit").Key, ""), ala) }, "revisit")
		over := run.seen("revisit")
		run.starts("revisit over its budget", func() { run.accepted(clicked("revisit", jan, over.Key, ""), jan) })
		run.inState(1, repository.AttemptHumanHandoff)
		if latest := run.attempts()[0].Activations; len(latest) != 2 {
			t.Fatalf("activations = %+v, want none for the refused revisit", latest)
		}
		again := run.seen("revisit")
		if !again.Admissible || again.Key == over.Key {
			t.Errorf("the query returns %+v in Human Handoff, want revisit admissible under another key than %q", again, over.Key)
		}
		run.looks()
		run.starts("revisit from the Human Handoff", func() { run.accepted(clicked("revisit", ala, again.Key, ""), ala) }, "revisit")
		run.inState(2, repository.AttemptActive)
	})
}

// actions-of-the-default-branch (UI-Q12): the work ended, so the actions are
// those of the Definition on the default branch, where revisit is now called
// recheck. While that Definition is invalid, the actions that would start the
// work again say so.
func TestActionsOfAFinishedAttemptComeFromTheDefaultBranch(t *testing.T) {
	t.Parallel()
	renamed := strings.ReplaceAll(actionsWorkflow, "omnigrex_action: revisit", "omnigrex_action: recheck")
	actionScenario(t, "actions-of-the-default-branch", actionFiles(), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.inState(1, repository.AttemptHumanHandoff)

		run.CommitDefaultBranch(run.bob, workflowFile("version: 1\nstages: {}\n"))
		run.Step()
		for _, name := range []string{"revisit", "resume"} {
			run.refusedFor(name, "", ".omnigrex/workflows/x.yaml")
		}
		run.inState(1, repository.AttemptHumanHandoff)

		run.CommitDefaultBranch(run.bob, workflowFile(renamed))
		run.Step()
		if slices.ContainsFunc(run.available(), func(action configurabletarget.AvailableAction) bool { return action.Name == "revisit" }) {
			t.Errorf("the query returns %+v, want no revisit, which the default branch renamed", run.available())
		}
		run.starts("the former name", func() {
			if result := run.act(clicked("revisit", ala, "former", "")); result.Accepted || !strings.Contains(result.Reason, "declares no action `revisit`") {
				t.Errorf("the former name = %+v, want it refused because no Stage declares it", result)
			}
		})
		seen := run.seen("recheck")
		if !seen.Admissible {
			t.Errorf("the query returns %+v, want recheck admissible", seen)
		}
		run.looks()
		run.starts("the new name", func() { run.accepted(clicked("recheck", ala, seen.Key, ""), ala) }, "revisit")
		run.inState(2, repository.AttemptActive)
	})
}

// required-text-of-a-new-attempt (UI-Q11, Q12): translate requires a text and
// starts a completed Work Item again. The query calls it admissible, without a
// text it starts nothing, and with one it does.
func TestAnActionThatStartsAnAttemptNeedsItsRequiredText(t *testing.T) {
	t.Parallel()
	workflow := v4Replace(t, actionsWorkflow, "        input: required\n", "        input: required\n        reactivates: [completed]\n")
	const lacks = "the action `translate` requires a text, and it was run without one."
	actionScenario(t, "required-text-of-a-new-attempt", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		number := run.begin(scriptedagent.Finish("finished", "Finished the greeting."))
		run.inState(1, repository.AttemptCompleted)
		seen := run.seen("translate")
		if !seen.Admissible || seen.Reason != "" {
			t.Errorf("the query returns %+v, want translate admissible", seen)
		}
		before := len(omnigrexCommentsOn(t, run.Run, number))
		run.starts("translate without a text", func() {
			if result := run.act(clicked("translate", ala, seen.Key, "")); result != (configurabletarget.ActionResult{Reason: lacks}) {
				t.Errorf("translate without a text = %+v, want it refused with %q", result, lacks)
			}
			run.Comment(run.bob, number, "/omnigrex translate")
		})
		if answers := omnigrexCommentsOn(t, run.Run, number)[before:]; len(answers) != 1 || !strings.Contains(answers[0], lacks) {
			t.Errorf("Omnigrex answered %q, want one comment that says %q", answers, lacks)
		}
		run.inState(1, repository.AttemptCompleted)
		run.looks()
		run.starts("translate with a text", func() { run.accepted(clicked("translate", ala, seen.Key, "Into Polish."), ala) }, "translate")
		run.inState(2, repository.AttemptActive)
	})
}

// inputs-after-the-round (UI-Q12): once the round is answered and its Stage
// ended, the query and the operation agree on each way to give input.
func TestTheQueryOfInputsAgreesAfterTheRoundEnded(t *testing.T) {
	t.Parallel()
	actionScenario(t, "inputs-after-the-round", actionFiles(), func(t *testing.T, run *actionRun) {
		agree := func(when string, want map[configurabletarget.ActionKind]bool) {
			t.Helper()
			targets := map[configurabletarget.ActionKind]string{configurabletarget.ActionAnswer: "R1", configurabletarget.ActionAmend: "A1"}
			for _, action := range run.available() {
				admissible, asked := want[action.Kind]
				if !asked {
					continue
				}
				result := run.act(configurabletarget.HumanAction{Kind: action.Kind, Target: targets[action.Kind], Text: "In English.", By: jan, Key: when})
				if action.Admissible != admissible || result.Accepted != admissible || result.Reason != action.Reason {
					t.Errorf("%s the query returns %+v and the operation %+v, want both to admit it: %t", when, action, result, admissible)
				}
			}
		}
		number := run.begin(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose Polish."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("ala's answer", func() {
			run.accepted(configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", By: ala, Key: "answer-1"}, ala)
		}, "look")
		run.inState(1, repository.AttemptActive)
		// A later Turn of the agent reads a correction, but no Stage runs.
		agree("while the Attempt is idle", map[configurabletarget.ActionKind]bool{
			configurabletarget.ActionAnswer: true, configurabletarget.ActionAmend: true, configurabletarget.ActionSteer: false,
		})

		run.CloseIssue(run.bob, number)
		run.Step()
		run.ReopenIssue(run.bob, number)
		run.Step()
		run.inState(1, repository.AttemptCancelled)
		agree("after the Attempt ended", map[configurabletarget.ActionKind]bool{
			configurabletarget.ActionAnswer: false, configurabletarget.ActionAmend: false, configurabletarget.ActionSteer: false,
		})
		run.looks()
		run.starts("revisit", func() { run.accepted(clicked("revisit", ala, run.seen("revisit").Key, ""), ala) }, "revisit")
		run.inState(2, repository.AttemptActive)
		// The round retired with its Attempt. An amendment of its answer is
		// refused as well, since no agent would read it (M9 slice U3). On GitHub
		// it is admitted and retired with the round (V7 r4 Q4).
		agree("in the next Attempt", map[configurabletarget.ActionKind]bool{
			configurabletarget.ActionAnswer: false, configurabletarget.ActionAmend: false, configurabletarget.ActionSteer: false,
		})
	})
}

// review-without-the-marker (UI-Q11): bob reviews the Work Item's Pull Request
// after alice replaced its description, so that Omnigrex's marker is gone.
func TestAReviewFindsItsWorkItemWithoutTheMarker(t *testing.T) {
	t.Parallel()
	onPull := "      - github_label: " + polishActionLabel + "\n        on: change_proposal\n"
	workflow := v4Replace(t, actionsWorkflow, onPull, onPull+"      - review: changes_requested\n")
	actionScenario(t, "review-without-the-marker", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		run.must(run.GitHub().EditPullRequestBody(run.alice, run.proposal(), "Alice explains it herself."))
		run.Step()
		run.looks()
		run.starts("bob's Review", func() { run.SubmitReview(run.bob, run.proposal(), githubapi.ReviewRequestChanges, "Shorten it.") }, "polish")
	})
}

// recorded-proposal-wins (UI-Q11): the description of W-1's Pull Request
// carries the marker of W-2. The command, the label, and the comment on it
// still belong to W-1, whose Change Proposal it is.
func TestTheRecordedChangeProposalWinsOverAMarker(t *testing.T) {
	t.Parallel()
	actionScenario(t, "recorded-proposal-wins", actionFiles(), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		pull := run.proposal()
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add a farewell", "Adds what was asked."), scriptedagent.Finish("opened", "Added the farewell."))
		run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 0, "Add a farewell", "Say goodbye."), bindingLabelX)
		settle(run.Run)
		pulls := run.GitHub().Projection().PullRequests
		if len(pulls) != 2 {
			t.Fatalf("Pull Requests = %+v, want one of each Work Item", pulls)
		}
		run.must(run.GitHub().EditPullRequestBody(run.alice, pull, run.bodyOf(pulls[1].Number)))
		run.Step()
		for what, act := range map[string]func(){
			"the command": func() { run.Comment(run.bob, pull, "/omnigrex polish") },
			"the label":   func() { run.AddLabel(run.bob, pull, polishActionLabel) },
		} {
			before := len(run.attempts()[0].Activations)
			run.looks()
			run.starts(what, act, "polish")
			if activations := run.attempts()[0].Activations; len(activations) != before+1 {
				t.Errorf("activations of W-1 after %s = %+v, want one more than %d", what, activations, before)
			}
		}
	})
}

// bodyOf is the description of the Pull Request number.
func (run *actionRun) bodyOf(number int) string {
	run.t.Helper()
	for _, pull := range run.pullRequestsOf(run.GitHub(), scenario.Repository) {
		if pull.Number == number {
			return pull.Body
		}
	}
	run.t.Fatalf("no Pull Request #%d", number)
	return ""
}

// waiting-reasons (UI-Q12): while the last Turn of a handed-off Attempt is
// still finishing, and while the actions of an ending outcome are still tried,
// no action starts, and the reason says what goes on.
func TestTheReasonsSayWhatIsStillGoingOn(t *testing.T) {
	t.Parallel()
	workflow := v4Replace(t, actionsWorkflow, "    max_activations_per_attempt: 9\n", "    max_activations_per_attempt: 1\n")
	actionScenario(t, "waiting-reasons/finishing", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.Script(baseline.Developer, scriptedagent.OutlastStop(), scriptedagent.Hook(func(ctx context.Context) error {
			run.accepted(clicked("polish", ala, run.seen("polish").Key, ""), ala)
			if err := run.StepOthers(ctx); err != nil {
				return err
			}
			run.inState(1, repository.AttemptHumanHandoff)
			for _, name := range []string{"revisit", "resume"} {
				const finishing = "a Turn of the ended Attempt 1 is still finishing. Try again once it has finished."
				seen := run.seen(name)
				if result := run.act(clicked(name, ala, seen.Key, "")); seen.Admissible || seen.Reason != finishing || result.Accepted || result.Reason != finishing {
					t.Errorf("the query returns %+v and the action %+v, want both to refuse %s with %q", seen, result, name, finishing)
				}
			}
			return nil
		}), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("polish that outlasts the Human Handoff", func() { run.accepted(clicked("polish", ala, run.seen("polish").Key, ""), ala) }, "polish")
	})

	commenting := v4Replace(t, actionsWorkflow, "      finished:\n        kind: done\n        ends_attempt: true\n", "      finished:\n        kind: done\n        ends_attempt: true\n        actions:\n          - github_comment: The greeting is finished.\n")
	actionScenario(t, "waiting-reasons/completing", workflowFile(commenting), func(t *testing.T, run *actionRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: fmt.Sprintf("/repos/%s/%s/issues/%d/comments", scenario.Owner, scenario.Repository, number), Body: "The greeting is finished.", Status: http.StatusBadGateway, Times: 2})
		run.Script(baseline.Developer, scriptedagent.Finish("finished", "Finished the greeting."))
		run.bind(run.GitHub(), number, bindingLabelX)
		if hits() == 0 {
			t.Fatal("the comment of the ending outcome was never tried")
		}
		run.inState(1, repository.AttemptActive)
		const completing = "the work is completing, so no further Stage starts in it."
		for _, name := range []string{"polish", "revisit"} {
			seen := run.seen(name)
			if result := run.act(clicked(name, ala, seen.Key, "")); seen.Admissible || seen.Reason != completing || result != (configurabletarget.ActionResult{Reason: completing}) {
				t.Errorf("the query returns %+v and the action %+v, want both to refuse %s with %q", seen, result, name, completing)
			}
		}
		settle(run.Run)
		run.inState(1, repository.AttemptCompleted)
	})
}
