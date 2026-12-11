package configurabletarget_test

// Phase-two slice V3 (plan sections 3.7-3.12 and 4; Q5, Q11, Q12, Q14, Q19,
// Q22): the review_fix change loop on the Developer's own Agent Session,
// per-Stage activation budgets, and the built-in Human Handoff state with
// its on_limit_exhausted and on_handoff hooks. The scenarios run on every
// target (memory, and postgres in the integration tier); a scenario that
// reads the Work Item runs on every readable target. They are written from
// the plan before the implementation.
//
// The Definition vocabulary is the one of
// internal/coordinator/definition/v3_test.go, the repository API the one of
// internal/coordinator/repository/repositorytest/handoff.go, and the GitHub
// settings the ones of internal/provider/github/githubsettings/v3_test.go.
//
// Expected behaviour of the targets, beside V2's (v2_test.go):
//
//   - Finish(baseline.OutcomeChangesRequested, summary) submits the native
//     review REQUEST_CHANGES before complete_stage, as V2 specifies; the
//     review_changes_requested evidence is the Reviewer App's latest native
//     review of the current head (Q5).
//   - Review evidence comes from the declaring activation: only native
//     reviews submitted after the review activation started count, so a
//     Reviewer review from before it is no evidence (V3 carry-over 5).
//   - A Stage activates at most max_activations_per_attempt times per
//     Attempt, 1 without it. An event whose activation would exceed the
//     budget is refused with BUDGET_EXHAUSTED, which the event records, and
//     the Work Item moves to Human Handoff with cause LIMIT_EXHAUSTED: the
//     refused Stage's on_limit_exhausted actions run first, then the
//     Workflow's on_handoff actions, each once (Q11, Q19). An activation
//     counts while it is pending or active and once it ended with an
//     agent-declared outcome; one that ended without an outcome does not
//     count (Q11).
//   - An activation that ends without an agent-declared outcome moves the
//     Work Item to Human Handoff at once, with no retry, its cause recorded:
//     NO_OUTCOME when the Turn completed without a declaration,
//     STEP_BUDGET_EXHAUSTED when its step budget stopped it, TURN_FAILED when
//     the Turn failed in the runtime (a crash or a deadline), and
//     MUTATIONS_UNRECONCILED when recovery could not reconcile its mutations
//     (V3 carry-overs 1 and 2). V7 later inserts the infrastructure retry
//     limit before TURN_FAILED.
//   - An effect whose bounded retries are exhausted moves the Work Item to
//     Human Handoff with cause EFFECT_FAILED (Q14). The effects queued
//     after it never run (SKIPPED), and the on_handoff actions run after
//     them. A failing on_handoff action never causes another handoff.
//   - An outcome with ends_attempt: true completes its Attempt once its
//     outcome actions took effect; if one of them fails for good, the
//     Attempt moves to Human Handoff instead, so a COMPLETED Attempt has
//     every effect done and COMPLETED stays final.
//   - Human Handoff is projected level-based on the Issue by the Developer
//     App as the label omnigrex:human-handoff, which .omnigrex/github.yaml
//     may rename with labels.human_handoff. It is exclusive with every Stage
//     status label and with the COMPLETED label (Q12, Q19). Comments are
//     one-off effects owned by hooks: the coordinator posts no comment of
//     its own at Human Handoff (plan section 3.11), so a Workflow that wants
//     one configures an on_handoff github_comment, as the legacy-equivalent
//     template does (DIVERGENCES entry 11).
//   - review_fix and development, Stages of one Agent Profile, run in the
//     one Agent Session of its Participant (Q22). A Turn chained into the
//     Session of the Turn that just ended starts without waiting for a
//     retry on a busy Session (V3 carry-over 4).

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	humanHandoffLabel = "omnigrex:human-handoff"
	// needsHumanLabel is the legacy Human Handoff label, which v3Setup's
	// settings file names Human Handoff.
	needsHumanLabel = "omnigrex:needs-human"
	// handoffComment is the on_handoff comment of v3Workflow.
	handoffComment = "A human needs to take over."

	// v3Workflow is the change loop of plan section 4 without the CI Stage
	// (V4): review requests changes, which activates review_fix on the
	// Developer Profile with the Issue, the Change Proposal, and the review
	// event; the published fix activates review again. review_fix may run
	// twice per Attempt (DIVERGENCES entry 14), review three times. Its
	// on_handoff comment is the legacy Human Handoff comment on the Issue
	// (DIVERGENCES entry 11). review_fix has no status label: V2 rejects a
	// status label of two Stages (Q19), so the legacy omnigrex:developing
	// during a fix is out of V3's scope (v3_parity_test.go).
	v3Workflow = `version: 1
on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    status_label: omnigrex:developing
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal; approve it or request changes.
    inputs: [issue, change_proposal]
    status_label: omnigrex:reviewing
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
        actions:
          - omnigrex_event: review.changes_requested
  review_fix:
    profile: developer
    instructions: Address the requested changes on the Change Proposal.
    inputs: [issue, change_proposal, event]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: review.changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`

	// v3Settings names COMPLETED and Human Handoff with the legacy labels,
	// so the baseline transcripts compare with the legacy goldens exactly.
	v3Settings = "version: 1\nlabels:\n  completed: omnigrex:pr-ready\n  human_handoff: omnigrex:needs-human\n"
)

// hooksWorkflow is v3Workflow with labelled hooks: on_handoff also adds a
// label, and review_fix's on_limit_exhausted adds a label and comments.
var hooksWorkflow = strings.Replace(strings.Replace(v3Workflow,
	"on_handoff:\n  - github_comment: A human needs to take over.\n",
	"on_handoff:\n  - github_label_add: work:handed-off\n  - github_comment: A human needs to take over.\n", 1),
	"    max_activations_per_attempt: 2\n",
	"    max_activations_per_attempt: 2\n    on_limit_exhausted:\n      - github_label_add: work:review-limit\n      - github_comment: The review loop reached its limit.\n", 1)

// v3Setup is the setup of V3's baseline scenarios.
var v3Setup = baseline.Setup{
	StartLabel:  bindingLabelX,
	ResumeLabel: legacyStartLabel,
	Files: map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
		".omnigrex/workflows/x.yaml":  v3Workflow,
		settingsFile:                  v3Settings,
	},
}

func v3Files(definition string) map[string]string {
	return map[string]string{".omnigrex/workflows/x.yaml": definition, settingsFile: v3Settings}
}

func v3BaselineScenario(t *testing.T, name string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(v3Setup) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// TestV3Baseline plays changes-requested-loop and
// review-limit-exhausted-handoff on every target: V3's specified
// transcripts, with the order of Omnigrex label changes and comments within
// a run of them free (DIVERGENCES entry 6), and the legacy goldens under
// the reviewed V3 scope rules of v3_parity_test.go.
func TestV3Baseline(t *testing.T) {
	for name, specified := range map[string]string{
		"changes-requested-loop":         v3ChangesRequestedLoop,
		"review-limit-exhausted-handoff": v3ReviewLimitExhaustedHandoff,
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run := scenario.Play(t, v3BaselineScenario(t, name), observedOn(t, target))
				if got, want := v3Scoped(t, "V3 replay", run.Transcript(), nil), v3Scoped(t, "V3 transcript", []byte(specified), nil); string(got) != string(want) {
					t.Errorf("transcript, Omnigrex label changes and comments canonical within each run:\n%s\nwant:\n%s", got, want)
				}
				compareV3WithLegacyGolden(t, name, run.Transcript())
			})
		})
	}
}

// scriptLoop scripts the Developer's proposal, one Reviewer Turn per
// verdict, and fixes Developer fix Turns.
func scriptLoop(run *scenario.Run, verdicts []string, fixes int) {
	scriptProposal(run)
	for _, verdict := range verdicts {
		run.Script(baseline.Reviewer, scriptedagent.Finish(verdict, "The greeting needs another look."))
	}
	for range fixes {
		run.Script(baseline.Developer, scriptedagent.PublishChanges("Addressed the review."), scriptedagent.Finish(baseline.OutcomePublished, "Addressed the review."))
	}
}

func admittedStages(run *scenario.Run) []string {
	var stages []string
	for _, admission := range run.Effects().Admissions {
		stages = append(stages, admission.Stage)
	}
	return stages
}

// wantHandoff checks that the Work Item's one Attempt is in Human Handoff
// for cause, with its Handoff naming an activation of the Attempt and no
// activation left pending or active, and returns the Attempt.
func wantHandoff(t *testing.T, item repository.WorkItem, cause repository.HandoffCause) repository.Attempt {
	t.Helper()
	if len(item.Attempts) != 1 {
		t.Fatalf("Attempts = %+v, want one", item.Attempts)
	}
	attempt := item.Attempts[0]
	if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil || attempt.Handoff.Cause != cause {
		t.Fatalf("Attempt = %+v with Handoff %+v, want HUMAN_HANDOFF for %s", attempt, attempt.Handoff, cause)
	}
	if !slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.ID == attempt.Handoff.Activation }) {
		t.Errorf("Handoff %+v names no activation of the Attempt %+v", attempt.Handoff, attempt.Activations)
	}
	for _, activation := range attempt.Activations {
		if activation.State != repository.ActivationEnded {
			t.Errorf("activation %+v of the handed-off Attempt, want it ENDED", activation)
		}
	}
	return attempt
}

// developerComments returns the bodies of the Developer App's comments on
// the Issue that contain text.
func developerComments(t *testing.T, run *scenario.Run, text string) []string {
	t.Helper()
	var bodies []string
	for _, comment := range issueComments(t, run) {
		if comment.User.Login == developerBot && strings.Contains(comment.Body, text) {
			bodies = append(bodies, comment.Body)
		}
	}
	return bodies
}

func countLines(lines []string, line string) int {
	count := 0
	for _, candidate := range lines {
		if candidate == line {
			count++
		}
	}
	return count
}

func labelAddition(label string) string {
	return fmt.Sprintf("POST /repos/acme/widgets/issues/1/labels labels=%q", label)
}

// review_fix continues the development Turn's Agent Session (Q22): both
// activations name the developer Participant, whose one Session both Turns
// ran in, and the whole loop runs in one Step, without a clock advance, so
// no Turn waited for a retry on a busy Session (V3 carry-over 4).
func TestReviewFixContinuesTheDeveloperSession(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v3Workflow))
		scriptLoop(run, []string{baseline.OutcomeChangesRequested}, 1)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The rename is done."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review", "review_fix", "review"}) {
			t.Fatalf("admitted Stages after one Step = %q, want the whole loop without a clock advance", stages)
		}
		wantCalls(t, run,
			scriptedagent.Call{Profile: baseline.Developer, Tool: "publish_changes", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "open_pr", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Reviewer, Tool: "submit_review", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "publish_changes", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Reviewer, Tool: "submit_review", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
		)
		wantIssue(t, run, []string{"omnigrex:pr-ready", bindingLabelX}, 0)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || len(item.Attempts[0].Activations) != 4 {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt with four activations", item.Attempts)
		}
		development, fix := item.Attempts[0].Activations[0], item.Attempts[0].Activations[2]
		if fix.Stage != "review_fix" || fix.Trigger != "review.changes_requested" || fix.Outcome != baseline.OutcomePublished {
			t.Errorf("third activation = %+v, want review_fix, triggered by review.changes_requested, ended published", fix)
		}
		if fix.Participant != development.Participant || development.Participant == "" {
			t.Errorf("review_fix Participant %q, development Participant %q, want the one developer Participant", fix.Participant, development.Participant)
		}
		if len(item.Participants) != 2 {
			t.Errorf("Participants = %+v, want the developer's and the reviewer's", item.Participants)
		}
	})
}

// chainedDevelopment chains two Stages of the developer Profile through
// proposal.published, with V2 constructs only.
const chainedDevelopment = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [issue, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// A Turn chained into the Agent Session of the Turn that just ended starts
// in the same Step, without waiting for a retry on a busy Session (V3
// carry-over 4), for any two Stages of one Profile.
func TestASameProfileChainStartsWithoutABusySessionWait(t *testing.T) {
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(chainedDevelopment))
		scriptProposal(run)
		run.Script(baseline.Developer, scriptedagent.PublishChanges("Polished the greeting."), scriptedagent.Finish(baseline.OutcomePublished, "Polished the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "polish"}) {
			t.Errorf("admitted Stages after one Step = %q, want development and polish without a clock advance", stages)
		}
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	})
}

// The third change request finds review_fix's budget of 2 used (Q11): the
// event that would activate a third fix is refused with BUDGET_EXHAUSTED,
// and the Work Item moves to Human Handoff with cause LIMIT_EXHAUSTED,
// naming that event and the review activation that emitted it. The status
// labels are gone, the Human Handoff label is on the Issue, and the
// on_handoff comment is posted once.
func TestTheReviewLimitHandsOff(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v3Workflow))
		scriptLoop(run, slices.Repeat([]string{baseline.OutcomeChangesRequested}, 3), 2)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review", "review_fix", "review", "review_fix", "review"}) {
			t.Errorf("admitted Stages = %q, want three reviews and two fixes", stages)
		}
		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffLimitExhausted)
		last := attempt.Activations[len(attempt.Activations)-1]
		if last.Stage != "review" || last.Outcome != baseline.OutcomeChangesRequested || attempt.Handoff.Activation != last.ID {
			t.Errorf("last activation %+v, Handoff %+v, want the third review, which requested changes, named by the Handoff", last, attempt.Handoff)
		}
		refused := slices.IndexFunc(item.Events, func(event repository.Event) bool { return event.ID == attempt.Handoff.Event })
		if refused < 0 {
			t.Fatalf("Handoff %+v names no event of %+v", attempt.Handoff, item.Events)
		}
		if event := item.Events[refused]; event.Name != "review.changes_requested" || event.Refusal != repository.RefusalBudgetExhausted || event.Activation != "" || event.SourceActivation != last.ID {
			t.Errorf("refused event = %+v, want review.changes_requested of the third review, refused BUDGET_EXHAUSTED", event)
		}
		wantIssue(t, run, []string{needsHumanLabel, bindingLabelX}, 1)
		if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
			t.Errorf("on_handoff comments = %q, want one", bodies)
		}
	})
}

// A Stage that re-triggers itself runs exactly its budget of activations,
// each ending in a declared outcome, and the next is refused (Q11).
func TestABudgetBoundsAStageThatRetriggersItself(t *testing.T) {
	selfLoop := strings.Replace(strings.Replace(strings.Replace(walkingSkeleton,
		"      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_event: work.again\n", 1),
		"        ends_attempt: true\n", "        actions:\n          - omnigrex_event: work.again\n", 1),
		"    profile: developer\n", "    profile: developer\n    max_activations_per_attempt: 2\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(selfLoop))
		scriptLoop(run, nil, 1)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development"}) {
			t.Errorf("admitted Stages = %q, want development twice", stages)
		}
		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffLimitExhausted)
		if len(item.Events) != 2 || item.Events[0].Activation != attempt.Activations[1].ID || item.Events[1].Refusal != repository.RefusalBudgetExhausted || attempt.Handoff.Event != item.Events[1].ID {
			t.Errorf("events = %+v, Handoff %+v, want the first work.again activating the second development and the second refused, named by the Handoff", item.Events, attempt.Handoff)
		}
		wantIssue(t, run, []string{humanHandoffLabel, bindingLabelX}, 0)
	})
}

// on_limit_exhausted of the refused Stage and the Workflow's on_handoff run
// once each, in that order, however often deliveries are replayed (Q11,
// Q19). A handoff for another cause runs on_handoff only.
func TestHandoffHooksRunOnce(t *testing.T) {
	t.Run("an exhausted limit", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, v3Files(hooksWorkflow))
			scriptLoop(run, slices.Repeat([]string{baseline.OutcomeChangesRequested}, 3), 2)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			for _, delivery := range run.GitHub().Deliveries() {
				run.Redeliver(delivery.ID)
			}
			run.Step()
			settle(run)

			mutations := omnigrexMutations(run.Effects())
			for _, label := range []string{"work:review-limit", "work:handed-off", needsHumanLabel} {
				if got := countLines(mutations, labelAddition(label)); got != 1 {
					t.Errorf("additions of %s = %d, want one", label, got)
				}
			}
			limit, handoff := developerComments(t, run, "The review loop reached its limit."), developerComments(t, run, handoffComment)
			if len(limit) != 1 || len(handoff) != 1 {
				t.Fatalf("on_limit_exhausted comments %q and on_handoff comments %q, want one each", limit, handoff)
			}
			comments := issueComments(t, run)
			first := slices.IndexFunc(comments, func(comment githubapi.IssueComment) bool {
				return strings.Contains(comment.Body, "The review loop reached its limit.")
			})
			second := slices.IndexFunc(comments, func(comment githubapi.IssueComment) bool { return strings.Contains(comment.Body, handoffComment) })
			if first > second {
				t.Errorf("the on_handoff comment precedes the on_limit_exhausted comment, want on_limit_exhausted first")
			}
			wantIssue(t, run, []string{needsHumanLabel, bindingLabelX, "work:handed-off", "work:review-limit"}, 2)
		})
	})
	t.Run("a failed Turn", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, v3Files(hooksWorkflow))
			run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."), scriptedagent.Crash())
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			mutations := omnigrexMutations(run.Effects())
			if got := countLines(mutations, labelAddition("work:handed-off")); got != 1 {
				t.Errorf("on_handoff label additions = %d, want one", got)
			}
			if got := countLines(mutations, labelAddition("work:review-limit")); got != 0 {
				t.Errorf("on_limit_exhausted label additions = %d, want none: no limit was exhausted", got)
			}
			if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
				t.Errorf("on_handoff comments = %q, want one", bodies)
			}
			wantIssue(t, run, []string{needsHumanLabel, bindingLabelX, "work:handed-off"}, 1)
		})
	})
}

// noOutcomeEndings are the Turn endings without an agent-declared outcome,
// with the cause each records (V3 carry-overs 1 and 2).
var noOutcomeEndings = map[string]struct {
	script []scriptedagent.Intent
	cause  repository.HandoffCause
	steps  bool
}{
	"no declaration": {script: []scriptedagent.Intent{
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."), scriptedagent.Finish("shipped", "Shipped it."),
	}, cause: repository.HandoffNoOutcome},
	"a refused declaration": {script: []scriptedagent.Intent{
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."),
	}, cause: repository.HandoffNoOutcome},
	"a crashed Runtime Process": {script: []scriptedagent.Intent{
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."), scriptedagent.Crash(),
	}, cause: repository.HandoffTurnFailed},
	"an agent that never answered": {script: []scriptedagent.Intent{scriptedagent.Hang()}, cause: repository.HandoffTurnFailed},
	"an exhausted step budget": {script: []scriptedagent.Intent{
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."), scriptedagent.ExhaustStepBudget(3),
	}, cause: repository.HandoffStepBudgetExhausted, steps: true},
}

// An activation that ends without an agent-declared outcome moves the Work
// Item to Human Handoff at once, with its cause, instead of leaving the
// Attempt ACTIVE and idle (V1 C5; V3 carry-overs 1 and 2): no retry, not
// even after a day, the development status label removed, and the Human
// Handoff label alone on the Issue beside the binding. A repeated binding
// label starts nothing (resumption is V5's omnigrex:run).
func TestAnActivationWithoutAnOutcomeHandsOff(t *testing.T) {
	withStatusLabel := strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status_label: omnigrex:developing\n", 1)
	for name, ending := range noOutcomeEndings {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				files := workflowFile(withStatusLabel)
				if ending.steps {
					files[".omnigrex/team/developer.md"] = strings.Replace(developerProfile, "model: scripted/agent\n", "model: scripted/agent\nmax_steps: 3\n", 1)
				}
				run, maintainer, issue, read := readableRun(t, target, files)
				run.Script(baseline.Developer, ending.script...)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				for range 24 {
					run.AdvanceClock(time.Hour)
					run.Step()
				}

				attempt := wantHandoff(t, mustRead(t, read), ending.cause)
				if len(attempt.Activations) != 1 || attempt.Activations[0].Outcome != "" || attempt.Handoff.Activation != attempt.Activations[0].ID {
					t.Errorf("activations %+v, Handoff %+v, want the one development activation, without an outcome, named by the Handoff", attempt.Activations, attempt.Handoff)
				}
				if admissions := run.Effects().Admissions; len(admissions) != 1 {
					t.Errorf("admissions = %+v, want the one development Turn, never retried", admissions)
				}
				wantIssue(t, run, []string{humanHandoffLabel, bindingLabelX}, 0)

				run.RemoveLabel(maintainer, issue, bindingLabelX)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if admissions := run.Effects().Admissions; len(admissions) != 1 {
					t.Errorf("admissions after a repeated binding label = %+v, want no new Turn", admissions)
				}
			})
		})
	}
}

// The repository's settings file renames the Human Handoff label (Q19).
func TestTheSettingsFileRenamesTheHumanHandoffLabel(t *testing.T) {
	onTargets(t, func(t *testing.T, target newTarget) {
		files := workflowFile(walkingSkeleton)
		files[settingsFile] = "version: 1\nlabels:\n  human_handoff: work:stuck\n"
		run, maintainer, issue := v2Run(t, target, files)
		run.Script(baseline.Developer, scriptedagent.Crash())
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantOmnigrexMutations(t, run, labelAddition("work:stuck"))
		wantIssue(t, run, []string{bindingLabelX, "work:stuck"}, 0)
	})
}

// The Human Handoff label is Omnigrex's own label of the repository, the
// default one or the one the settings file names: a Definition whose Stage
// status label or label action names it, in any case, is rejected when the
// Issue is bound (Q7, Q19).
func TestTheHumanHandoffLabelRejectsTheBinding(t *testing.T) {
	const renamed = "version: 1\nlabels:\n  human_handoff: work:stuck\n"
	withStatusLabel := func(label string) string {
		return strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status_label: "+label+"\n", 1)
	}
	for name, tc := range map[string]struct{ definition, settings string }{
		"the renamed label as a status label":         {withStatusLabel("work:stuck"), renamed},
		"the renamed label in another case":           {withStatusLabel("Work:Stuck"), renamed},
		"the renamed label in an on_handoff action":   {strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\non_handoff:\n  - github_label_remove: work:stuck\n", 1), renamed},
		"the default label as a status label":         {withStatusLabel(humanHandoffLabel), ""},
		"the default label in an on_start action":     {strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: Omnigrex:Human-Handoff\n", 1), ""},
		"the COMPLETED label in an on_handoff action": {strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\non_handoff:\n  - github_label_add: omnigrex:completed\n", 1), ""},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				files := workflowFile(tc.definition)
				if tc.settings != "" {
					files[settingsFile] = tc.settings
				}
				run, maintainer, issue := v2Run(t, target, files)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if admissions := run.Effects().Admissions; len(admissions) != 0 {
					t.Errorf("admissions = %+v, want none", admissions)
				}
				wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
			})
		})
	}
}

// effectFailureWorkflow is the review chain whose development outcome adds
// a label before it emits proposal.published, with on_handoff hooks.
var effectFailureWorkflow = strings.Replace(strings.Replace(reviewWorkflow,
	"version: 1\n", "version: 1\non_handoff:\n  - github_label_add: work:handed-off\n  - github_comment: A human needs to take over.\n", 1),
	"        actions:\n          - omnigrex_event: proposal.published\n",
	"        actions:\n          - github_label_add: work:published\n          - omnigrex_event: proposal.published\n", 1)

// effect-failure-exhausted-handoff (plan section 6.4): an action whose
// bounded retries are exhausted moves the Work Item to Human Handoff with
// cause EFFECT_FAILED, naming the FAILED effect (Q14). The effects queued
// after it, the review Turn's submission among them, never run: no review
// starts. The on_handoff actions run once after them, the Human Handoff
// label replaces the status labels, and Omnigrex calls GitHub no more.
func TestEffectFailureExhaustedHandoff(t *testing.T) {
	const maxTries = 8
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(effectFailureWorkflow))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		settle(run)

		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffEffectFailed)
		index, failed := effectOf(t, item, "github_label_add", "work:published")
		if failed.State != repository.EffectFailed || failed.Tries != maxTries || attempt.Handoff.Effect != failed.ID {
			t.Errorf("the failing effect = %+v, Handoff %+v, want it FAILED after %d tries and named by the Handoff", failed, attempt.Handoff, maxTries)
		}
		hooks := 0
		for _, later := range item.Effects[index+1:] {
			switch {
			case later.State == repository.EffectSkipped && later.Tries == 0:
			case later.State == repository.EffectDone && (later.Value == "work:handed-off" || later.Value == handoffComment):
				hooks++
			default:
				t.Errorf("effect %+v after the FAILED one, want it SKIPPED and never tried, or a DONE on_handoff action", later)
			}
		}
		if hooks != 2 {
			t.Errorf("DONE on_handoff effects after the FAILED one = %d, want both", hooks)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want development only", stages)
		}
		wantIssue(t, run, []string{humanHandoffLabel, bindingLabelX, "work:handed-off"}, 1)
		if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
			t.Errorf("on_handoff comments = %q, want one", bodies)
		}

		calls, mutations := hits(), len(run.Effects().Mutations)
		for range 48 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		if hits() != maxTries || calls != maxTries || len(run.Effects().Mutations) != mutations {
			t.Errorf("the failing action was called %d and then %d times, GitHub mutations grew from %d to %d, want %d calls and no growth",
				calls, hits(), mutations, len(run.Effects().Mutations), maxTries)
		}
	})
}

// An outcome that ends the Attempt completes it only once its actions took
// effect: when one fails for good, the Attempt moves to Human Handoff, not
// COMPLETED, and the COMPLETED label is never projected (Q14, Q28).
func TestAFailedActionOfTheCompletingOutcomeHandsOff(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(labelActions))
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffEffectFailed)
		if attempt.Activations[0].Outcome != baseline.OutcomePublished {
			t.Errorf("activation = %+v, want its published declaration kept", attempt.Activations[0])
		}
		for _, line := range omnigrexMutations(run.Effects()) {
			if line == completion {
				t.Errorf("Omnigrex mutation %s: the Attempt was projected COMPLETED", line)
			}
		}
		wantIssue(t, run, []string{humanHandoffLabel, bindingLabelX}, 0)
	})
}

// A failing on_handoff action is bounded like every action, and causes no
// further handoff: the Attempt stays in Human Handoff for its first cause,
// the escalation already happened, so the FAILED action blocks nothing and
// the actions after it run in order (V3 fix round 1, C2), the Human Handoff
// label is projected all the same, and Omnigrex calls the failing action no
// more.
func TestAFailingHandoffHookDoesNotLoop(t *testing.T) {
	hooked := strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\non_handoff:\n  - github_label_add: work:handed-off\n  - github_comment: A human needs to take over.\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(hooked))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:handed-off", Status: http.StatusBadGateway, Times: -1,
		})
		run.Script(baseline.Developer, scriptedagent.Crash())
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		calls := hits()
		for range 48 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffTurnFailed)
		if attempt.Handoff.Effect != "" {
			t.Errorf("Handoff = %+v, want the Turn's failure, not the hook's", attempt.Handoff)
		}
		if calls != 8 || hits() != calls {
			t.Errorf("the failing hook action was called %d and then %d times, want 8 and no more", calls, hits())
		}
		if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
			t.Errorf("on_handoff comments = %q, want the one after the failing action", bodies)
		}
		wantIssue(t, run, []string{humanHandoffLabel, bindingLabelX}, 1)
	})
}

// Review evidence comes from the review activation itself (V3 carry-over
// 5): a native review by the Reviewer App of the same head, submitted
// before the review activation started, is no evidence for its outcome.
// The outcome names are no portable verdict, so the review Turn submits no
// review of its own; its declaration is refused, and the activation ends
// without an outcome.
func TestReviewEvidenceFromBeforeTheActivationIsRefused(t *testing.T) {
	stale := map[string]struct {
		definition, outcome string
		event               githubapi.ReviewEvent
	}{
		"an approval": {
			definition: strings.ReplaceAll(v3Workflow, "      approved:\n", "      lgtm:\n"), outcome: "lgtm", event: githubapi.ReviewApprove,
		},
		"a change request": {
			definition: strings.ReplaceAll(v3Workflow, "      changes_requested:\n", "      needs_work:\n"), outcome: "needs_work", event: githubapi.ReviewRequestChanges,
		},
	}
	for name, tc := range stale {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, v3Files(tc.definition))
				var hookErr error
				scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
					hookErr = reviewAsApp(run, scenario.ReviewerApp, tc.event, "Reviewed early.")
					return hookErr
				}))
				run.Script(baseline.Reviewer, scriptedagent.Finish(tc.outcome, "Reviewed."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				if hookErr != nil {
					t.Fatalf("the scenario's early review failed: %v", hookErr)
				}
				if calls := run.AgentCalls(); len(calls) == 0 || calls[len(calls)-1] != (scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.ToolError}) {
					t.Errorf("agent calls = %+v, want the Reviewer's %s refused with a tool error", calls, tc.outcome)
				}
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
					t.Errorf("admitted Stages = %q, want development and review only", stages)
				}
				wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
				wantIssue(t, run, []string{needsHumanLabel, bindingLabelX}, 1)
			})
		})
	}
}

// A Change Proposal replaced before the review Turn is submitted is
// permanent (Q20): the submission fails at once, without the bounded
// retries of a transient failure, and the Work Item moves to Human Handoff
// with cause EFFECT_FAILED (V3 carry-over 6).
func TestAReplacedChangeProposalAtSubmissionHandsOffAtOnce(t *testing.T) {
	replaced := &atomic.Bool{}
	replaced.Store(true)
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Provider.GitHub = replacedGitHub{GitHub: config.Provider.GitHub, replaced: replaced}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	run.AdvanceClock(time.Minute)
	run.Step()

	item := mustRead(t, composed.items.read)
	attempt := wantHandoff(t, item, repository.HandoffEffectFailed)
	failed := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool { return effect.ID == attempt.Handoff.Effect })
	if failed < 0 || item.Effects[failed].State != repository.EffectFailed || item.Effects[failed].Tries != 1 {
		t.Errorf("effects = %+v, Handoff %+v, want the review Turn's submission FAILED after one try", item.Effects, attempt.Handoff)
	}
	wantNoReviewNorCompletion(t, run)
	wantIssue(t, run, []string{humanHandoffLabel, bindingLabelX}, 0)
}
