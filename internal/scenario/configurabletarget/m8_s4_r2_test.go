package configurabletarget_test

// M8 slice S4, fix round 2: a resume note whose Turn was never submitted, the
// texts of actions in the resume context, and what the reviews found untested.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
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
