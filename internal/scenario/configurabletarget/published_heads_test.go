package configurabletarget_test

// A published head counts until it was reported (decision 0080, amended
// 2026-12-27): an outcome of kind change_proposal_published also holds for the
// current head of the Change Proposal that Omnigrex published for the Work Item in
// an earlier Turn, unless an accepted outcome of that kind already reported it. The
// scenarios run on the shipped Workflow development, whose waiting outcome has
// another name, so that a Turn waits without asking (configurabletarget.AsksOnFinish).

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	accepted = scriptedagent.Succeeded
	refused  = scriptedagent.ToolError
)

// opening is how the first Turn publishes the Change Proposal.
var opening = scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked.")

// publishedRun is a movingRun that counts what the Developer declared.
type publishedRun struct {
	*movingRun
	declarations int
}

// publishedFiles are the shipped files with the outcome waits instead of needs_input.
func publishedFiles(t *testing.T) map[string]string {
	t.Helper()
	files := shippedFiles(t)
	files[templateWorkflow] = strings.ReplaceAll(files[templateWorkflow], "      needs_input:", "      waits:")
	return files
}

// publishedScenario runs play as the scenario name on every target, where Ann
// created W-1, which has no Linked Issue.
func publishedScenario(t *testing.T, name string, files map[string]string, play func(t *testing.T, run *publishedRun)) {
	t.Helper()
	movingScenario(t, name, files, func(t *testing.T, moving *movingRun) { play(t, &publishedRun{movingRun: moving}) })
}

// develops scripts a Turn of the Developer.
func (run *publishedRun) develops(intents ...scriptedagent.Intent) {
	run.Script(baseline.Developer, intents...)
}

// starts starts the Workflow and returns the head that its first Turn published.
func (run *publishedRun) starts() string {
	run.t.Helper()
	run.acts(configurabletarget.ActionStart, developmentFlow, "")
	return run.proposal().Head.SHA
}

// steers is an intent during which Ann gives an instruction to the agent that works.
func (run *publishedRun) steers(text string) scriptedagent.Intent {
	return scriptedagent.Hook(func(ctx context.Context) error {
		result, err := run.core.Act(ctx, "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionSteer, Text: text, By: ann, Key: uuid.NewString()})
		if err == nil && !result.Accepted {
			return errors.New("the instruction was refused: " + result.Reason)
		}
		return err
	})
}

// answers answers the question round as Ann.
func (run *publishedRun) answers(round string) {
	run.t.Helper()
	result, err := run.core.Act(run.t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: round, Text: "Yes, in English.", By: ann, Key: uuid.NewString()})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("the answer to %s = %+v, want it accepted", round, result)
	}
	run.Step()
}

// checked ends the checks of the head with conclusion.
func (run *publishedRun) checked(conclusion string) {
	run.t.Helper()
	run.SetCheckRun(run.proposal().Head.SHA, baseline.CheckName, "completed", conclusion)
	run.passes(baseline.CIPollInterval)
	run.Step()
}

// reviewed lets the checks of the head pass, after which the Reviewer declares outcome.
func (run *publishedRun) reviewed(outcome string) {
	run.t.Helper()
	run.Script(baseline.Reviewer, scriptedagent.Finish(outcome, "Looked at the greeting."))
	run.checked("success")
}

// wantDeclared checks what became of the Developer's declarations since the last call.
func (run *publishedRun) wantDeclared(when string, want ...scriptedagent.Status) {
	run.t.Helper()
	var got []scriptedagent.Status
	for _, call := range run.AgentCalls() {
		if call.Profile == baseline.Developer && call.Tool == "complete_stage" {
			got = append(got, call.Status)
		}
	}
	if since := got[run.declarations:]; !slices.Equal(since, want) {
		run.t.Fatalf("%s the Developer's declarations were %q, want %q", when, since, want)
	}
	run.declarations = len(got)
}

// wantReported checks that the Developer published head alone, that the activations of
// stage reported it, and that the work goes on to its end.
func (run *publishedRun) wantReported(stage, head string) {
	run.t.Helper()
	if current := run.proposal().Head.SHA; current != head {
		run.t.Errorf("the head is %s, want %s, which was published before", current, head)
	}
	attempts := run.item(1).Attempts
	ran := activationsOf(attempts[len(attempts)-1], stage)
	if len(ran) == 0 || ran[len(ran)-1].Outcome != "published" || ran[len(ran)-1].OutcomeHead != head {
		run.t.Fatalf("the activations of %s are %+v, want the last to report %s", stage, ran, head)
	}
	run.reviewed(baseline.OutcomeApproved)
	run.inState("completed")
}

// Ann gives an instruction after the Developer published, so its report is refused
// and it yields. The instruction needs no change, so its next Turn reports what the
// first one published.
func TestAPublicationIsReportedAfterAnInstructionThatNeedsNoChange(t *testing.T) {
	t.Parallel()
	publishedScenario(t, "published-head-after-an-instruction", publishedFiles(t), func(t *testing.T, run *publishedRun) {
		run.develops(opening, run.steers("Greet in English."), scriptedagent.Declare("published", "Added the greeting."), scriptedagent.Finish("waits", "Reading the instruction."))
		run.develops(scriptedagent.AssessInput("It greets in English already."), scriptedagent.Finish("published", "Added the greeting."))
		head := run.starts()
		run.wantDeclared("in both Turns", refused, accepted, accepted)
		run.wantReported("development", head)
	})
}

// The Developer asks after it published, and the answer needs no change: at first,
// when the Work Item has no association with the Change Proposal yet, and for a fix.
func TestAPublicationIsReportedAfterAnAnswerThatNeedsNoChange(t *testing.T) {
	t.Parallel()
	asks := []scriptedagent.Intent{scriptedagent.Ask("language", "Is English right?"), scriptedagent.Finish("waits", "Asked for the language.")}
	reports := []scriptedagent.Intent{scriptedagent.AssessInput("English is right."), scriptedagent.Finish("published", "Added the greeting.")}
	publishedScenario(t, "published-head-after-an-answer/development", publishedFiles(t), func(t *testing.T, run *publishedRun) {
		run.develops(append([]scriptedagent.Intent{opening}, asks...)...)
		head := run.starts()
		run.develops(reports...)
		run.answers("R1")
		run.wantDeclared("in both Turns", accepted, accepted)
		run.wantReported("development", head)
	})
	publishedScenario(t, "published-head-after-an-answer/review_fix", publishedFiles(t), func(t *testing.T, run *publishedRun) {
		run.develops(opening, scriptedagent.Finish("published", "Added the greeting."))
		run.starts()
		run.develops(append([]scriptedagent.Intent{scriptedagent.PublishChanges("Revise the greeting.")}, asks...)...)
		run.reviewed(baseline.OutcomeChangesRequested)
		fixed := run.proposal().Head.SHA
		run.develops(reports...)
		run.answers("R1")
		run.wantDeclared("in the three Turns", accepted, accepted, accepted)
		run.wantReported("review_fix", fixed)
	})
}

// The same on GitHub alone: the maintainer answers in a comment on the Issue.
func TestAPublicationIsReportedAfterAnAnswerOnGitHub(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5AskingCIGate))
		head := askOnAnOpenedProposal(t, run, maintainer, issue, read)
		run.Script(baseline.Developer, scriptedagent.AssessInput("The greeting is in English already."), scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		item := mustRead(t, read)
		if development := activationsOf(item.Attempts[0], "development"); len(development) != 1 || development[0].OutcomeHead != head {
			t.Errorf("development = %+v, want it to report %s", development, head)
		}
		wantAssociationRefs(t, item)
	})
}

// The Developer published and then handed the work over. The Turn that resumes it has
// nothing left to change and reports what is published, also when the Change Proposal
// was closed meanwhile and another Turn opened a new one from the same head.
func TestAnUnreportedPublicationIsReportedAfterAHumanHandoff(t *testing.T) {
	t.Parallel()
	reports := scriptedagent.Finish("published", "Added the greeting.")
	publishedScenario(t, "published-head-after-a-human-handoff/the same Change Proposal", publishedFiles(t), func(t *testing.T, run *publishedRun) {
		run.develops(opening, scriptedagent.Finish("blocked", "Is this right?"))
		head := run.starts()
		run.attemptsIn(repository.AttemptHumanHandoff)
		run.develops(reports)
		run.acts(configurabletarget.ActionResume, "", "It is right.")
		run.wantDeclared("in both Attempts", accepted, accepted)
		run.wantReported("development", head)
	})
	publishedScenario(t, "published-head-after-a-human-handoff/a new Change Proposal", publishedFiles(t), func(t *testing.T, run *publishedRun) {
		run.develops(opening, scriptedagent.Finish("blocked", "Is this right?"))
		head := run.starts()
		run.ClosePullRequest(run.bob, run.proposal().Number)
		run.Step()
		run.develops(
			scriptedagent.Invoke("open_pr", map[string]any{"title": "Add the greeting", "body": "Adds what was asked."}),
			scriptedagent.Ask("language", "Is English right?"), scriptedagent.Finish("waits", "Asked for the language."))
		run.acts(configurabletarget.ActionResume, "", "Open it again.")
		run.develops(scriptedagent.AssessInput("English is right."), reports)
		run.answers("R1")
		run.wantDeclared("in the three Turns", accepted, accepted, accepted)
		if development := activationsOf(run.item(1).Attempts[1], "development"); len(development) != 1 || development[0].OutcomeHead != head {
			t.Errorf("development = %+v, want it to report %s", development, head)
		}
	})
}

// A Turn published and failed before it declared anything. The retry of a fix, which
// works on the Work Item's Change Proposal, reports what is published. The retry of the
// first Turn is a request without a Change Proposal, as that Turn's was, so it has none
// to report unless it replays open_pr (TestARetryReplaysTheMutationsOfTheTurnItRetries):
// the work that a person resumes does.
func TestAPublicationOfATurnThatFailedIsReported(t *testing.T) {
	t.Parallel()
	opens := scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue.")
	reports := scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting.")
	for stage, play := range map[string]func(t *testing.T, run *scenario.Run, starts, resumes func()){
		"development": func(_ *testing.T, run *scenario.Run, starts, resumes func()) {
			run.Script(baseline.Developer, opens, scriptedagent.Crash())
			run.Script(baseline.Developer, scriptedagent.Declare(baseline.OutcomePublished, "Added the greeting."), scriptedagent.Finish(baseline.OutcomeBlocked, "It is published already."))
			run.Script(baseline.Developer, reports)
			starts()
			resumes()
		},
		"ci_fix": func(t *testing.T, run *scenario.Run, starts, _ func()) {
			run.Script(baseline.Developer, opens, reports)
			run.Script(baseline.Developer, scriptedagent.PublishChanges("Repair the greeting."), scriptedagent.Crash())
			run.Script(baseline.Developer, reports)
			starts()
			reportCheck(t, run, baseline.CheckName, "completed", "failure")
		},
	} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := deployedRun(t, target, map[string]string{templateWorkflow: repositoryFile(t, templateWorkflow)}, 1)
				labels := func(label string) func() {
					return func() {
						run.AddLabel(maintainer, issue, label)
						run.Step()
					}
				}
				play(t, run, labels(templateBindingLabel), labels(legacyStartLabel))

				head, attempts := proposalHead(t, run), mustRead(t, read).Attempts
				attempt := attempts[len(attempts)-1]
				if ran := activationsOf(attempt, stage); len(ran) != 1 || ran[0].Outcome != baseline.OutcomePublished || ran[0].OutcomeHead != head {
					t.Errorf("%s = %+v with the Handoff %+v, want it to report the head %s", stage, ran, attempt.Handoff, head)
				}
			})
		})
	}
}

// An already reported head is no report of a new publication: after a person's or the
// Reviewer's request for changes, after failed checks, and in a later Attempt, the
// Developer has to publish something new.
func TestAReportedHeadIsNotReportedAgain(t *testing.T) {
	t.Parallel()
	published := scriptedagent.Finish("published", "Added the greeting.")
	fixes := []scriptedagent.Intent{scriptedagent.Declare("published", "Nothing to change."), scriptedagent.PublishChanges("Revise the greeting."), scriptedagent.Finish("published", "Revised the greeting.")}
	for name, requests := range map[string]func(run *publishedRun){
		"a person requests changes": func(run *publishedRun) {
			run.reviewed(baseline.OutcomeApproved)
			run.develops(fixes...)
			review := givenReview{Verdict: "changes_requested", Text: "Shorten it.", Commit: run.offered().ReviewCommit}
			run.wantAccepted("Ann's Review", run.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
		},
		"the Reviewer requests changes": func(run *publishedRun) {
			run.develops(fixes...)
			run.reviewed(baseline.OutcomeChangesRequested)
		},
		"the checks fail": func(run *publishedRun) {
			run.develops(fixes...)
			run.checked("failure")
		},
		"the work resumes in a later Attempt": func(run *publishedRun) {
			run.develops(scriptedagent.Finish("blocked", "Which part?"))
			run.reviewed(baseline.OutcomeChangesRequested)
			run.wantDeclared("before the Human Handoff", accepted)
			run.develops(fixes...)
			run.acts(configurabletarget.ActionResume, "", "The first line.")
		},
	} {
		publishedScenario(t, "reported-head-is-not-reported-again when "+name, publishedFiles(t), func(t *testing.T, run *publishedRun) {
			run.develops(opening, published)
			head := run.starts()
			run.wantDeclared("at first", accepted)
			requests(run)
			run.wantDeclared("when "+name, refused, accepted)
			if run.proposal().Head.SHA == head {
				t.Errorf("the head is still %s, want the Developer's fix", head)
			}
		})
	}
}

// Bob pushes on top of what the Developer published. Nobody reported that head, but
// Omnigrex did not publish it, and what it did publish is no longer the head.
func TestAHeadThatAPersonPushedIsNotReported(t *testing.T) {
	t.Parallel()
	publishedScenario(t, "pushed-head-is-not-reported", publishedFiles(t), func(t *testing.T, run *publishedRun) {
		run.develops(opening, scriptedagent.Ask("language", "Is English right?"), scriptedagent.Finish("waits", "Asked for the language."))
		run.starts()
		run.PushBranch(run.bob, branch, map[string]string{"greeting.txt": "Hello from Bob.\n"})
		run.Step()
		run.develops(scriptedagent.AssessInput("English is right."), scriptedagent.Declare("published", "Added the greeting."),
			scriptedagent.PublishChanges("Keep what Bob wrote."), scriptedagent.Finish("published", "Added the greeting."))
		run.answers("R1")
		run.wantDeclared("in both Turns", accepted, refused, accepted)
	})
}

// The Developer published a fix and handed the work over. Ann starts the Reviewer on
// it, whose request for changes verified that head, but reports no publication: the
// Developer still can.
func TestAReviewedHeadIsNoReportedHead(t *testing.T) {
	t.Parallel()
	files := publishedFiles(t)
	workflow := v4Replace(t, files[templateWorkflow], "      - omnigrex_event: ci.passed\n    outcomes:",
		"      - omnigrex_event: ci.passed\n      - omnigrex_action: look\n        description: Lets the Reviewer look now.\n        reactivates: [human_handoff]\n    outcomes:")
	files[templateWorkflow] = strings.ReplaceAll(workflow, "inputs: [work_item, change_proposal, event]", "inputs: [work_item, change_proposal, {event: {optional: true}}]")
	publishedScenario(t, "reviewed-head-is-no-reported-head", files, func(t *testing.T, run *publishedRun) {
		run.develops(opening, scriptedagent.Finish("published", "Added the greeting."))
		run.starts()
		run.develops(scriptedagent.PublishChanges("Revise the greeting."), scriptedagent.Finish("blocked", "Is this right?"))
		run.reviewed(baseline.OutcomeChangesRequested)
		fixed := run.proposal().Head.SHA
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeChangesRequested, "Say why it is right."))
		run.develops(scriptedagent.Finish("published", "It is right, because it greets."))
		run.acts(configurabletarget.ActionDeclared, "look", "")
		run.wantDeclared("in the three Turns", accepted, accepted, accepted)
		run.wantReported("review_fix", fixed)
	})
}

// Each Attempt's outcomes have the kinds of its own Definition: a head that an Attempt
// reported stays reported when the Definition gives its outcome another kind later.
func TestAReportedHeadStaysReportedUnderAChangedDefinition(t *testing.T) {
	t.Parallel()
	const reports = "      published:\n        kind: change_proposal_published\n"
	files := publishedFiles(t)
	changed := strings.Replace(files[templateWorkflow], reports, "      published:\n        kind: blocked\n        description: Declare when you are stuck.\n      opened:\n        kind: change_proposal_published\n", 1)
	if changed == files[templateWorkflow] {
		t.Fatal("the development Workflow has no outcome to change")
	}
	publishedScenario(t, "reported-head-under-a-changed-definition", files, func(t *testing.T, run *publishedRun) {
		run.develops(opening, scriptedagent.Finish("published", "Added the greeting."))
		run.starts()
		run.develops(scriptedagent.Finish("blocked", "Which part?"))
		run.reviewed(baseline.OutcomeChangesRequested)
		run.CommitDefaultBranch(run.bob, map[string]string{templateWorkflow: changed})
		run.develops(scriptedagent.Declare("published", "Nothing to change."), scriptedagent.Finish("blocked", "Which part?"))
		run.acts(configurabletarget.ActionResume, "", "The first line.")
		if attempts := run.item(1).Attempts; len(attempts) != 2 || attempts[0].Definition == attempts[1].Definition {
			t.Fatalf("the Attempts are %s, want two of different Definitions", described(attempts))
		}
		run.wantDeclared("in the two Attempts", accepted, accepted, refused, accepted)
	})
}
