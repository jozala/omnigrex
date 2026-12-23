package configurabletarget_test

// M8 slice S4, fix round 2: a resume note whose Turn was never submitted, the
// texts of actions in the resume context, and what the reviews found untested.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// submissions are the effects that submit a Turn of W-1.
func (run *actionRun) submissions() []repository.Effect {
	run.t.Helper()
	id, err := run.repositories().WorkItems.Numbered(run.t.Context(), 1)
	run.must(err)
	item, err := run.repositories().WorkItems.Get(run.t.Context(), id)
	run.must(err)
	return effectsOf(item, "submit_turn")
}

// failsOnce fails the next GitHub call with method on path whose body contains
// body.
func (run *actionRun) failsOnce(method, path, body string) (hits func() int) {
	return run.GitHub().InjectFault(fakegithub.Fault{
		Method: method, Path: "/repos/" + scenario.Owner + "/" + scenario.Repository + path, Body: body, Status: http.StatusBadGateway, Times: 1,
	})
}

// resume-note-outlives-a-lost-turn (UI-Q40): ala resumes with a note, and jan's
// action over the budget hands the Attempt off before its Turn is submitted:
// before the submission's first try, which waits for a comment, or while it
// waits for its second. No agent ran, so once jan resumes without a note, the
// Turn gets ala's.
func TestAResumeNoteOutlivesATurnThatWasNeverSubmitted(t *testing.T) {
	t.Parallel()
	const note, started = "Call the file welcome.txt.", "Development starts."
	workflow := v4Replace(t, resumableWorkflow, "    inputs: []\n", "    inputs: []\n    on_start:\n      - github_comment: "+started+"\n")
	workflow = v4Replace(t, workflow, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_action: again\n        description: Try it again.\n")
	for name, tc := range map[string]struct {
		fail  func(run *actionRun, number int) (hits func() int)
		tries int
	}{
		"before-its-first-try": {func(run *actionRun, number int) func() int {
			return run.failsOnce(http.MethodPost, fmt.Sprintf("/issues/%d/comments", number), started)
		}, 0},
		"between-its-tries": {func(run *actionRun, _ int) func() int {
			return run.failsOnce(http.MethodGet, "/contents/.omnigrex", "")
		}, 1},
	} {
		actionScenario(t, "resume-note-outlives-a-lost-turn/"+name, workflowFile(workflow), func(t *testing.T, run *actionRun) {
			number := run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
			run.inState(1, repository.AttemptHumanHandoff)
			hits := tc.fail(run, number)
			run.accepted(clicked("resume", ala, run.seen("resume").Key, note), ala)
			run.inState(2, repository.AttemptActive)
			if waiting := run.submissions(); hits() != 1 || len(waiting) != 2 || waiting[1].State != repository.EffectPending || waiting[1].Tries != tc.tries {
				t.Fatalf("after %d failed calls the submissions are %+v, want the second PENDING after %d tries", hits(), waiting, tc.tries)
			}
			run.starts("the action over the budget", func() { run.accepted(clicked("again", jan, run.seen("again").Key, ""), jan) })
			run.inState(2, repository.AttemptHumanHandoff)
			if submitted := run.submissions(); len(submitted) != 2 || submitted[0].State != repository.EffectDone || submitted[1].State != repository.EffectSkipped || submitted[1].Tries != tc.tries+1 {
				t.Errorf("submissions = %+v, want the first DONE and the second SKIPPED, which found its activation ended", submitted)
			}

			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
			run.starts("the resume without a note", func() { run.accepted(clicked("resume", jan, run.seen("resume").Key, ""), jan) }, "development")
			wantSaid(t, run.latestPrompt(), note, ala.Name)
			if since := "\nSince the Human Handoff of Attempt 1, humans wrote in the Work Item's conversation, oldest first:\n"; !strings.Contains(run.latestPrompt(), since) {
				t.Errorf("the prompt lacks %q:\n%s", since, run.latestPrompt())
			}
		})
	}
}

// unrecordedAcceptance is a platform that accepts every Turn request, but whose
// answer to the request of a resumed activation is lost once.
type unrecordedAcceptance struct {
	turnexecution.TurnRequests
	mutex    sync.Mutex
	accepted int
}

func (requests *unrecordedAcceptance) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	acceptance, err := requests.TurnRequests.Submit(ctx, request)
	requests.mutex.Lock()
	defer requests.mutex.Unlock()
	if requests.accepted++; err == nil && requests.accepted == 2 {
		return turnexecution.TurnAcceptance{}, errors.New("the platform's answer was lost")
	}
	return acceptance, err
}

// A submission that waits for its retry is DONE when its activation ended or
// waits because the agent declared an outcome: the platform had accepted the
// Turn. So the next agent Turn does not get the Human Handoff that the resumed
// one was told of.
func TestATurnWhoseAcceptanceWasLostStillGotTheResumeNote(t *testing.T) {
	t.Parallel()
	workflow := v4Replace(t, resumableWorkflow, "        kind: change_proposal_published\n        ends_attempt: true\n", "        kind: done\n        actions:\n          - omnigrex_event: greeting.written\n")
	workflow = v4Replace(t, workflow, "      blocked:\n", "      needs_input:\n        kind: needs_human_input\n      blocked:\n")
	workflow += "  proofread:\n    profile: developer\n    instructions: Proofread the greeting.\n    inputs: []\n    triggers:\n      - omnigrex_event: greeting.written\n    outcomes:\n      looked:\n        kind: done\n"
	for name, outcome := range map[string]string{"ended": baseline.OutcomePublished, "waits": baseline.OutcomeNeedsInput} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			composed := &composition{turns: func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
				return &unrecordedAcceptance{TurnRequests: turns}
			}}
			run, maintainer, issue := composedRun(t, composed, workflowFile(workflow))
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			settle(run)
			run.Script(baseline.Developer, scriptedagent.Finish(outcome, "Wrote the greeting."))
			run.Script(baseline.Developer, scriptedagent.Finish("looked", "Proofread the greeting."))
			run.AddLabel(maintainer, issue, legacyStartLabel)
			settle(run)

			submitted := effectsOf(mustRead(t, composed.items.read), "submit_turn")
			if len(submitted) < 2 || submitted[1].State != repository.EffectDone || submitted[1].Tries != 2 || submitted[1].LastError == "" {
				t.Fatalf("submissions = %+v, want the second DONE at its second try", submitted)
			}
			prompts := profilePrompts(run, baseline.Developer)
			if resumes := "This Stage resumes Attempt 1"; !strings.Contains(onlyPrompt(t, prompts, 1, "Developer"), resumes) {
				t.Errorf("the resumed prompt lacks %q:\n%s", resumes, prompts[1])
			}
			if name == "ended" {
				wantAbsent(t, "the Turn after the resumed one", onlyPrompt(t, prompts, 2, "Developer"), "Human Handoff")
			}
		})
	}
}

// action-text-in-the-resume-context (UI-Q40, 0108): what a person wrote for an
// action in Omnigrex is a text that a human wrote since the Human Handoff, as
// the command comment on GitHub is. An action without a text is not. The newest
// text is cut when it is too long, and an older one is left out.
func TestTheResumeContextHasTheTextOfAnAction(t *testing.T) {
	t.Parallel()
	const short, wish = "The checks were down.", "Shorten it."
	long := strings.Repeat("x", 17000)
	for name, tc := range map[string]struct {
		note, text, said string
	}{
		"with-a-text": {short, wish, `  - Jan Lis (human) acted: "Asked for the action polish with the text:\nShorten it."` + "\n"},
		"after-long":  {long, wish, `  - Jan Lis (human) acted: "Asked for the action polish with the text:\nShorten it."` + "\n  1 older entries were truncated from this list to keep it within 16000 characters; read them with "},
		"too-long":    {short, long, "  The text of the first entry here was truncated to its first 16000 characters; read it whole with "},
		"none":        {short, "", ""},
	} {
		actionScenario(t, "action-text-in-the-resume-context/"+name, workflowFile(gatedWorkflow), func(t *testing.T, run *actionRun) {
			run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
			run.timesOut(1)
			run.accepted(clicked("resume", ala, run.seen("resume").Key, tc.note), ala)
			run.Step()
			run.timesOut(2)
			run.looks()
			run.looks()
			run.starts("polish", func() { run.accepted(clicked("polish", jan, run.seen("polish").Key, tc.text), jan) }, "polish", "proofread")
			prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 1, "Developer")
			if tc.said == "" {
				wantAbsent(t, "an action without a text", prompt, "Asked for the action", "Resumed the work")
			}
			if !strings.Contains(prompt, tc.said) {
				t.Errorf("the prompt lacks %q:\n%s", tc.said, prompt)
			}
			if tc.text != long && tc.note != long {
				wantSaid(t, prompt, tc.note, ala.Name)
			}
		})
	}
}

// checks-of-a-closed-change-proposal (UI-Q11, Q12): an outcome recorded the
// Change Proposal, which bob then closed. The query, the operation, and the
// command on the Issue and on the Pull Request agree that check starts nothing,
// and Omnigrex explains each command on the Issue.
func TestAnActionDoesNotCheckAClosedChangeProposal(t *testing.T) {
	t.Parallel()
	workflow := v4Replace(t, gatedWorkflow, "      - omnigrex_event: proposal.ready\n    outcomes:", "      - omnigrex_action: check\n        description: Check the Change Proposal.\n    outcomes:")
	workflow = v4Replace(t, workflow, "        kind: change_proposal_published\n        actions:\n          - omnigrex_event: proposal.ready\n", "        kind: change_proposal_published\n")
	actionScenario(t, "checks-of-a-closed-change-proposal", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		const none = "no open Change Proposal for the Stage `ci` to evaluate"
		number := run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		if seen := run.seen("check"); !seen.Admissible {
			t.Errorf("the query returns %+v while the Change Proposal is open, want check admissible", seen)
		}
		pull := run.proposal()
		run.ClosePullRequest(run.bob, pull)
		run.Step()
		run.inState(1, repository.AttemptActive)
		run.refusedFor("check", "", none)
		for _, on := range []int{number, pull} {
			before, beside := len(omnigrexCommentsOn(t, run.Run, number)), len(omnigrexCommentsOn(t, run.Run, pull))
			run.starts(fmt.Sprintf("the command on #%d", on), func() { run.Comment(run.bob, on, "/omnigrex check") })
			if answers := omnigrexCommentsOn(t, run.Run, number)[before:]; len(answers) != 1 || !strings.Contains(answers[0], none) {
				t.Errorf("Omnigrex answered the command on #%d with %q, want one comment on the Issue that says %q", on, answers, none)
			}
			if after := omnigrexCommentsOn(t, run.Run, pull); len(after) != beside {
				t.Errorf("Omnigrex wrote %q on the Pull Request, want nothing there", after[beside:])
			}
		}
		if attempts := run.attempts(); len(attempts) != 1 || len(attempts[0].Activations) != 1 {
			t.Errorf("Attempts = %s, want no ci", described(attempts))
		}
	})
}

// answer-beside-an-ended-round (UI-Q12): the round of the Attempt that the
// closure ended is retired, and the next Attempt asked another one. The query
// calls an answer admissible for that one, which takes it, and R1 takes none.
func TestAnAnswerIsAdmissibleForTheOpenRoundBesideAnEndedOne(t *testing.T) {
	t.Parallel()
	actionScenario(t, "answer-beside-an-ended-round", actionFiles(), func(t *testing.T, run *actionRun) {
		number := run.begin(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.CloseIssue(run.bob, number)
		run.Step()
		run.ReopenIssue(run.bob, number)
		run.Step()
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which tone?"))
		run.starts("resume", func() { run.accepted(clicked("resume", ala, run.seen("resume").Key, ""), ala) }, "look")
		if answer := run.input(configurabletarget.ActionAnswer); !answer.Admissible || answer.Reason != "" {
			t.Errorf("the query returns %+v beside the ended round, want answer admissible", answer)
		}
		if result := run.act(configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", By: ala, Key: "answer-1"}); result.Accepted || result.Reason == "" {
			t.Errorf("an answer to the ended round = %+v, want it refused with a reason", result)
		}
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose a formal tone."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("the answer to R2", func() {
			run.accepted(configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R2", Text: "Formal.", By: ala, Key: "answer-2"}, ala)
		}, "look")
	})
}

// input is what the query says of the way kind to give input.
func (run *actionRun) input(kind configurabletarget.ActionKind) configurabletarget.AvailableAction {
	run.t.Helper()
	actions := run.available()
	index := slices.IndexFunc(actions, func(action configurabletarget.AvailableAction) bool { return action.Kind == kind })
	if index < 0 {
		run.t.Fatalf("the query returns %+v without %s", actions, kind)
	}
	return actions[index]
}

// later-turn-in-a-new-session (UI-Q40): the resumed Stage runs no agent, and
// the Stage after it runs an agent that never worked on this Work Item. Its
// prompt has the detail of the Human Handoff and says that its Agent Session
// holds none of that work.
func TestTheNextAgentAfterAResumeHearsThatItsSessionIsNew(t *testing.T) {
	t.Parallel()
	const session = "Your Agent Session is new and holds none of that work; read the Work Item and its conversation to pick it up.\n"
	workflow := v4Replace(t, gatedWorkflow, "  polish:\n    profile: developer\n", "  polish:\n    profile: reviewer\n")
	begin := func(run *actionRun) {
		run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		run.timesOut(1)
		run.accepted(clicked("resume", ala, run.seen("resume").Key, "The checks are up again."), ala)
		run.Step()
		run.inState(2, repository.AttemptActive)
	}
	// hears checks the first prompt of polish, which starts by do: it tells of
	// the Human Handoff of the Attempt number and of the new Agent Session.
	hears := func(t *testing.T, run *actionRun, start string, number int, do func()) {
		t.Helper()
		run.Script(baseline.Reviewer, scriptedagent.Finish("looked", "Polished the greeting."))
		run.looks()
		run.starts("the next agent", do, "polish", "proofread")
		prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Reviewer), 0, "Reviewer")
		handoff := run.attempts()[number-1].Handoff
		told := fmt.Sprintf("\n%s Attempt %d of the Work Item, which moved to Human Handoff (%s) with the reported detail %q.\n", start, number, handoff.Cause, handoff.Detail)
		if handoff.Detail == "" || !strings.Contains(prompt, told) || !strings.Contains(prompt, session) {
			t.Errorf("the prompt lacks %q or %q:\n%s", told, session, prompt)
		}
	}
	actionScenario(t, "later-turn-in-a-new-session/once", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		begin(run)
		hears(t, run, "This is the first agent Turn since a human resumed", 1, run.passes)
	})
	// The first Turn of polish was never submitted, so its Agent Session holds
	// nothing either, though the Attempt that was resumed last ran polish.
	commenting := v4Replace(t, workflow, "    instructions: Polish the greeting.\n", "    instructions: Polish the greeting.\n    on_start:\n      - github_comment: Polishing starts.\n")
	actionScenario(t, "later-turn-in-a-new-session/never-submitted", workflowFile(commenting), func(t *testing.T, run *actionRun) {
		begin(run)
		hits := run.failsOnce(http.MethodPost, "/issues/2/comments", "Polishing starts.")
		run.passes()
		run.Step()
		if hits() != 1 || len(activationsOf(run.attempts()[1], "polish")) != 1 {
			t.Fatalf("Attempts = %s after %d failed comments, want polish started and its Turn waiting", described(run.attempts()), hits())
		}
		run.starts("the action over the budget", func() { run.accepted(clicked("polish", jan, run.seen("polish").Key, ""), jan) })
		run.inState(2, repository.AttemptHumanHandoff)
		hears(t, run, "This Stage resumes", 2, func() { run.accepted(clicked("resume", jan, run.seen("resume").Key, ""), jan) })
	})
	// The same in the Attempt in which another agent worked.
	actionScenario(t, "later-turn-in-a-new-session/never-submitted-beside-another", workflowFile(commenting), func(t *testing.T, run *actionRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		run.bind(run.GitHub(), number, bindingLabelX)
		hits := run.failsOnce(http.MethodPost, "/issues/2/comments", "Polishing starts.")
		run.passes()
		run.Step()
		if waiting := run.submissions(); hits() != 1 || len(waiting) != 2 || waiting[0].State != repository.EffectDone || waiting[1].Tries != 0 {
			t.Fatalf("after %d failed comments the submissions are %+v, want the Turn of look DONE and that of polish never tried", hits(), waiting)
		}
		run.starts("the action over the budget", func() { run.accepted(clicked("polish", jan, run.seen("polish").Key, ""), jan) })
		run.inState(1, repository.AttemptHumanHandoff)
		hears(t, run, "This Stage resumes", 1, func() { run.accepted(clicked("resume", jan, run.seen("resume").Key, ""), jan) })
	})
}

// note-reaches-one-turn (UI-Q40): the resumed agent asks a question. The Turn
// that reads the answer belongs to the same activation and does not get the
// Human Handoff and the note again.
func TestAContinuedTurnDoesNotGetTheResumeNoteAgain(t *testing.T) {
	t.Parallel()
	const note = "Call the file welcome.txt."
	workflow := v4Replace(t, actionsWorkflow, "    instructions: Look at the Work Item.\n    inputs: [work_item]\n", "    instructions: Look at the Work Item.\n    inputs: []\n")
	actionScenario(t, "note-reaches-one-turn", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.starts("resume with a note", func() { run.accepted(clicked("resume", ala, run.seen("resume").Key, note), ala) }, "look")
		wantSaid(t, run.latestPrompt(), note, ala.Name)
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose Polish."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("the answer", func() {
			run.accepted(configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", By: ala, Key: "answer-1"}, ala)
		}, "look")
		wantAbsent(t, "the continued Turn", run.latestPrompt(), note, "Human Handoff")
	})
}

// inadmissible-inputs-name-a-reason (UI-Q12): why no answer and no amendment is
// admissible: nobody asked or answered, and, once the next Attempt started
// while the round of the last one still has to be retired, the work of the round
// ended.
func TestInadmissibleInputsNameTheirReason(t *testing.T) {
	t.Parallel()
	const ended = "the work that this belongs to has ended, so no agent would read it."
	answer := configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", By: ala, Key: "answer-1"}
	actionScenario(t, "inadmissible-inputs-name-a-reason/nothing-asked", actionFiles(), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		for kind, reason := range map[configurabletarget.ActionKind]string{
			configurabletarget.ActionAnswer: "no agent asked a question.",
			configurabletarget.ActionAmend:  "no human input was accepted that could be amended.",
		} {
			if seen := run.input(kind); seen.Admissible || seen.Reason != reason {
				t.Errorf("the query returns %+v, want %s inadmissible because %q", seen, kind, reason)
			}
		}
	})
	workflow := v4Replace(t, actionsWorkflow, "    max_activations_per_attempt: 9\n    triggers:\n      - omnigrex_action: polish\n", "    max_activations_per_attempt: 1\n    triggers:\n      - omnigrex_action: polish\n")
	workflow = v4Replace(t, workflow, "stages:\n", "on_handoff:\n  - github_comment: A human needs to take over.\nstages:\n")
	workflow = v4Replace(t, workflow, "      looked:\n        kind: done\n      blocked:\n        kind: blocked\n  translate:", "      looked:\n        kind: done\n      needs_input:\n        kind: needs_human_input\n      blocked:\n        kind: blocked\n  translate:")
	actionScenario(t, "inadmissible-inputs-name-a-reason/still-to-retire", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.starts("polish", func() { run.accepted(clicked("polish", ala, run.seen("polish").Key, ""), ala) }, "polish")
		if seen := run.input(configurabletarget.ActionAnswer); !seen.Admissible {
			t.Fatalf("the query returns %+v while the agent waits, want answer admissible", seen)
		}
		// The comment of the Human Handoff waits for its retry, and what the
		// next Attempt queued, the retirement first, waits behind it.
		hits := run.failsOnce(http.MethodPost, "/issues/2/comments", "A human needs to take over.")
		run.accepted(clicked("polish", ala, run.seen("polish").Key, ""), ala)
		run.inState(1, repository.AttemptHumanHandoff)
		run.accepted(clicked("resume", ala, run.seen("resume").Key, ""), ala)
		run.inState(2, repository.AttemptActive)
		if hits() != 1 {
			t.Fatalf("the comment of the Human Handoff failed %d times, want once", hits())
		}
		if seen := run.input(configurabletarget.ActionAnswer); seen.Admissible || seen.Reason != ended {
			t.Errorf("the query returns %+v, want answer inadmissible because %q", seen, ended)
		}
		if result := run.act(answer); result != (configurabletarget.ActionResult{Reason: ended}) {
			t.Errorf("the answer = %+v, want it refused because %q", result, ended)
		}
		run.AdvanceClock(time.Hour)
		run.looks()
		settle(run.Run)
		if seen := run.input(configurabletarget.ActionAnswer); seen.Admissible || seen.Reason != ended {
			t.Errorf("the query returns %+v once the round is retired, want answer inadmissible because %q", seen, ended)
		}
	})
}
