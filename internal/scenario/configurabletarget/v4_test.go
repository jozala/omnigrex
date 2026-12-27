package configurabletarget_test

// Phase-two slice V4 (plan sections 3.3, 3.9, and 4; Q10, Q11, Q12, Q15,
// Q17, Q18): the CI gate, through the scenario driver on every target. The
// tests are written from the plan before the implementation; the Definition
// vocabulary is the one internal/coordinator/definition/v4_test.go
// specifies.
//
// The behavior they specify, beside V3's:
//
//   - A github_checks activation runs no Turn and holds no Participant
//     (Q15, Q22). While it polls, it is the Attempt's one active activation,
//     admits no Turn, and shows its status label.
//   - Its outcome is decided by the coordinator's own read of the selected
//     checks at the Change Proposal head (Q10), never by an agent: passed
//     when every selected check passed, failed when one failed, and
//     timed_out when the deadline passed first. Checks the Stage does not
//     select never decide it.
//   - When the head moves while it polls, the activation evaluates the new
//     head from then on: results of the old head no longer count, and the
//     outcome's event carries the new head. The deadline is absolute from
//     the activation's start and is not extended (legacy retarget).
//   - The events of its outcomes carry the evaluated head and a payload
//     whose outcome is the Stage's and whose summary lists the failing
//     checks, bounded and sanitized (Q17, Q18): the ci_fix Turn gets the
//     failing checks, and the review Turn the CI result, through their
//     event input (V4 carry-overs 2 and 3).
//   - A github_checks activation counts against no budget (Q11): the
//     budgets of the agent Stages that re-trigger it bound the loop, so
//     ci_fix's budget, not ci's, hands the Work Item off with LIMIT_EXHAUSTED
//     and on_limit_exhausted. Budgets are per Attempt and never reset by a
//     success (DIVERGENCES entry 17, V4 carry-over 1).
//   - A deadline that passes hands off with cause CHECKS_TIMED_OUT when the
//     Stage defines no timed_out outcome; with one, its actions run as for
//     any outcome.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	waitingForCILabel = "omnigrex:waiting-for-ci"

	// v4Workflow is the change loop of plan section 4 with its CI gate, the
	// legacy-equivalent template of the baseline scenarios: the published
	// Change Proposal activates ci, which waits for the check run ci, the
	// baseline scenarios' only check, for at most 60 minutes, the legacy
	// timeout of the baseline Setup. passed starts review, failed starts
	// ci_fix on the Developer Profile, at most three times per Attempt, as
	// the legacy coordinator repairs CI three times; both fixes re-trigger
	// ci. ci shows the legacy wait label omnigrex:waiting-for-ci. Without a
	// timed_out outcome, the deadline hands off (CHECKS_TIMED_OUT).
	v4Workflow = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: omnigrex:developing}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  ci:
    kind: github_checks
    status: {github_label: omnigrex:waiting-for-ci}
    checks:
      - name: ci
    deadline: 60m
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        actions:
          - omnigrex_event: ci.failed
  ci_fix:
    profile: developer
    instructions: Make the failing checks pass on the Change Proposal.
    inputs: [work_item, change_proposal, event]
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: ci.failed
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal; approve it or request changes.
    inputs: [work_item, change_proposal, event]
    status: {github_label: omnigrex:reviewing}
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: ci.passed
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
    inputs: [work_item, change_proposal, event]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: review.changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`

	ciLimitComment = "The CI repair loop reached its limit."
)

// v4Setup is the setup of V4's baseline scenarios.
var v4Setup = baseline.Setup{
	StartLabel:  bindingLabelX,
	ResumeLabel: legacyStartLabel,
	Files: map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
		".omnigrex/workflows/x.yaml":  withStates(noticeOnly(v4Workflow), legacyStates),
	},
}

func v4BaselineScenario(t *testing.T, name string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(v4Setup) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// v4Replace replaces old in v4Workflow, once, or fails the test.
func v4Replace(t *testing.T, content, old, replacement string) string {
	t.Helper()
	if !strings.Contains(content, old) {
		t.Fatalf("the Workflow has no %q", old)
	}
	return strings.Replace(content, old, replacement, 1)
}

// TestV4Baseline plays the CI baselines and review-approve on every target:
// V4's specified transcripts, with the order of Omnigrex label changes and
// comments within a run of them free (DIVERGENCES entry 6), and the legacy
// goldens under the reviewed V4 scope rules of v4_parity_test.go, which
// compare the CI gate's ordering and its wait label exactly.
func TestV4Baseline(t *testing.T) {
	t.Parallel()
	for name, expected := range v4Baselines {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run := scenario.Play(t, v4BaselineScenario(t, name), observedOn(t, target))
				if got, want := v3Scoped(t, "V4 replay", run.Transcript(), nil), v3Scoped(t, "V4 transcript", []byte(expected.specified), nil); string(got) != string(want) {
					t.Errorf("transcript, Omnigrex label changes and comments canonical within each run:\n%s\nwant:\n%s", got, want)
				}
				compareV4WithLegacyGolden(t, name, run.Transcript())
			})
		})
	}
}

// proposalHead is the head commit of the open Change Proposal.
func proposalHead(t *testing.T, run *scenario.Run) string {
	t.Helper()
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Number == pullRequest && pull.State == "open" {
			return pull.HeadSHA
		}
	}
	t.Fatal("no open Change Proposal")
	return ""
}

// reportCheck sets the check run name of the Change Proposal head and lets
// the next poll of the checks run.
func reportCheck(t *testing.T, run *scenario.Run, name, status, conclusion string) {
	t.Helper()
	run.SetCheckRun(proposalHead(t, run), name, status, conclusion)
	run.AdvanceClock(baseline.CIPollInterval)
	run.Step()
}

// profilePrompts returns the prompts of the Turns of profile, in order.
func profilePrompts(run *scenario.Run, profile string) []string {
	var got []string
	for _, turn := range run.AgentTurns() {
		if turn.Profile == profile {
			got = append(got, turn.Prompt)
		}
	}
	return got
}

// activationsOf returns the activations of the Attempt's Stage.
func activationsOf(attempt repository.Attempt, stage string) []repository.Activation {
	var got []repository.Activation
	for _, activation := range attempt.Activations {
		if activation.Stage == stage {
			got = append(got, activation)
		}
	}
	return got
}

func scriptFixes(run *scenario.Run, fixes int) {
	for range fixes {
		run.Script(baseline.Developer, scriptedagent.PublishChanges("Fixed the failing check."), scriptedagent.Finish(baseline.OutcomePublished, "Fixed the failing check."))
	}
}

// While ci polls, it is the Attempt's one active activation: it holds no
// Participant and runs no Turn, so a healthy wait admits no Turn and spends
// no runtime work, however long it lasts (legacy
// TestReviewGateSharedObserverPersistsAndFencesTargets, and the Pi gate's
// "Pending CI does not admit the Reviewer and allocates no runtime work").
func TestAChecksActivationRunsNoTurnWhilePolling(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		for range 10 {
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()
		}

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Fatalf("admitted Stages while CI is pending = %q, want only development", stages)
		}
		if turns := run.AgentTurns(); len(turns) != 1 {
			t.Errorf("prompted Turns while CI is pending = %d, want only the development Turn", len(turns))
		}
		item := mustRead(t, read)
		attempt, found := item.ActiveAttempt()
		if !found {
			t.Fatalf("Attempts = %+v, want one active", item.Attempts)
		}
		ci := activationsOf(*attempt, "ci")
		if len(ci) != 1 || ci[0].State != repository.ActivationActive {
			t.Fatalf("ci activations = %+v, want one active", ci)
		}
		if ci[0].Participant != "" || ci[0].TurnRequestID != "" || ci[0].Capabilities != nil {
			t.Errorf("ci activation = %+v, want no Participant, no Turn request, and no grant", ci[0])
		}
		active := 0
		for _, activation := range attempt.Activations {
			if activation.State != repository.ActivationEnded {
				active++
			}
		}
		if active != 1 {
			t.Errorf("activations = %+v, want ci the one active or pending activation", attempt.Activations)
		}
		if len(item.Participants) != 1 || item.Participants[0].Profile != "developer" {
			t.Errorf("Participants = %+v, want only the developer's: ci holds none", item.Participants)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, waitingForCILabel) || slices.Contains(labels, reviewingLabel) || slices.Contains(labels, developingLabel) {
			t.Errorf("Issue labels while CI is pending = %q, want ci's status label alone", labels)
		}

		reportCheck(t, run, baseline.CheckName, "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Fatalf("admitted Stages after CI passed = %q, want review after development", stages)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, "omnigrex:pr-ready") {
			t.Errorf("Issue labels after the approval = %q, want COMPLETED", labels)
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, waitingForCILabel) {
			t.Errorf("Issue labels after CI passed = %q, want no wait label", labels)
		}
	})
}

// The coordinator evaluates the checks of the current Change Proposal head
// (Q10). When a human pushes while ci polls, the results of the old head no
// longer decide ci, and its outcome's event names the new head, which the
// next Stage gets as its Change Proposal and event inputs.
func TestTheHeadMovingWhilePollingRestartsTheEvaluation(t *testing.T) {
	t.Parallel()
	for name, oldResult := range map[string]string{
		"a success of the old head": "success",
		"a failure of the old head": "failure",
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, v3Files(v4Workflow))
				scriptProposal(run)
				run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The maintainer's change is right."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				old := proposalHead(t, run)
				run.SetCheckRun(old, baseline.CheckName, "in_progress", "")
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()
				moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()

				run.SetCheckRun(old, baseline.CheckName, "completed", oldResult)
				for range 3 {
					run.AdvanceClock(baseline.CIPollInterval)
					run.Step()
				}
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
					t.Fatalf("admitted Stages after %s = %q, want none but development: the head moved", name, stages)
				}

				run.SetCheckRun(moved, baseline.CheckName, "completed", "success")
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
					t.Fatalf("admitted Stages after the new head passed = %q, want review", stages)
				}
				reviews := profilePrompts(run, baseline.Reviewer)
				if len(reviews) != 1 {
					t.Fatalf("Reviewer prompts = %q, want one", reviews)
				}
				for _, want := range []string{
					"Pull Request #2 at head " + moved,
					"Event ci.passed from Stage ci at head " + moved,
				} {
					if !strings.Contains(reviews[0], want) {
						t.Errorf("the review prompt lacks %q:\n%s", want, reviews[0])
					}
				}
				if strings.Contains(reviews[0], old) {
					t.Errorf("the review prompt names the old head %s:\n%s", old, reviews[0])
				}
			})
		})
	}
}

// The deadline is absolute from the activation's start: a head change
// restarts the evaluation but does not extend the deadline (legacy
// TestReviewGateSharedObserverPersistsAndFencesTargets).
func TestAHeadMoveKeepsTheDeadline(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		run.AdvanceClock(40 * time.Minute)
		run.Step()
		moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		run.SetCheckRun(moved, baseline.CheckName, "in_progress", "")
		// 59 minutes after ci started, one minute before its deadline: the
		// minute on either side keeps the check clear of the deadline
		// itself, where the evaluation times out, and of the real time that
		// passes on the postgres target.
		run.AdvanceClock(18 * time.Minute)
		run.Step()
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempt = %+v before the deadline, want it active", item.Attempts[0])
		}
		run.AdvanceClock(2 * time.Minute)
		run.Step()

		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffCause("CHECKS_TIMED_OUT"))
		ci := activationsOf(attempt, "ci")
		if len(ci) != 1 || attempt.Handoff.Activation != ci[0].ID {
			t.Errorf("Handoff %+v, ci activations %+v: want the one ci activation timed out", attempt.Handoff, ci)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want no Turn after development", stages)
		}
	})
}

// Checks that ci does not select never decide it: a failing or pending
// check of another name neither fails nor holds the gate, and a passing one
// does not pass it.
func TestChecksNotSelectedAreIgnored(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		reportCheck(t, run, "docs", "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Fatalf("admitted Stages after an unselected check passed = %q, want only development", stages)
		}
		run.SetCheckRun(proposalHead(t, run), "lint", "completed", "failure")
		run.SetCheckRun(proposalHead(t, run), "e2e", "in_progress", "")
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Fatalf("admitted Stages = %q, want review after the selected check passed, whatever the others", stages)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, "omnigrex:pr-ready") {
			t.Errorf("Issue labels = %q, want COMPLETED", labels)
		}
	})
}

// The ci_fix Turn gets the failing checks through its event input, and the
// review Turn the CI result (V4 carry-overs 2 and 3; Q17, Q18): the event
// names its source Stage ci and the evaluated head, and its payload the
// outcome and a summary of the failing selected checks only.
func TestTheCIResultReachesTheNextTurnThroughItsEvent(t *testing.T) {
	t.Parallel()
	selected := v4Replace(t, v4Workflow, "    checks:\n      - name: ci\n", "    checks:\n      - name: unit-tests\n      - name: lint\n")
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, v3Files(selected))
		scriptProposal(run)
		scriptFixes(run, 1)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		failed := proposalHead(t, run)
		run.SetCheckRun(failed, "lint", "completed", "success")
		reportCheck(t, run, "unit-tests", "completed", "failure")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix"}) {
			t.Fatalf("admitted Stages after a selected check failed = %q, want ci_fix", stages)
		}
		fixes := profilePrompts(run, baseline.Developer)
		if len(fixes) != 2 {
			t.Fatalf("Developer prompts = %d, want development and ci_fix", len(fixes))
		}
		for _, want := range []string{
			"Pull Request #2 at head " + failed,
			"Event ci.failed from Stage ci at head " + failed,
			"after outcome failed",
			"unit-tests",
			"failure",
		} {
			if !strings.Contains(fixes[1], want) {
				t.Errorf("the ci_fix prompt lacks %q:\n%s", want, fixes[1])
			}
		}
		if strings.Contains(fixes[1], "lint") {
			t.Errorf("the ci_fix prompt names the passing check lint, want only the failing checks:\n%s", fixes[1])
		}

		passed := proposalHead(t, run)
		run.SetCheckRun(passed, "lint", "completed", "success")
		reportCheck(t, run, "unit-tests", "completed", "success")
		reviews := profilePrompts(run, baseline.Reviewer)
		if len(reviews) != 1 {
			t.Fatalf("Reviewer prompts = %q, want one", reviews)
		}
		for _, want := range []string{"Event ci.passed from Stage ci at head " + passed, "after outcome passed"} {
			if !strings.Contains(reviews[0], want) {
				t.Errorf("the review prompt lacks %q:\n%s", want, reviews[0])
			}
		}
	})
}

// ci counts against no budget (Q11): ci_fix's budget bounds the CI repair
// loop, so the failure after the last admitted repair is refused, which runs
// ci_fix's on_limit_exhausted hook once and hands the Work Item off with
// LIMIT_EXHAUSTED, without a review.
func TestTheCIRepairLimitRunsOnLimitExhaustedAndHandsOff(t *testing.T) {
	t.Parallel()
	limited := v4Replace(t, v4Workflow, "    max_activations_per_attempt: 3\n    triggers:\n      - omnigrex_event: ci.failed\n",
		"    max_activations_per_attempt: 1\n    on_limit_exhausted:\n      - github_label_add: work:ci-limit\n      - github_comment: "+ciLimitComment+"\n    triggers:\n      - omnigrex_event: ci.failed\n")
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(limited))
		scriptProposal(run)
		scriptFixes(run, 1)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		reportCheck(t, run, baseline.CheckName, "completed", "failure")
		reportCheck(t, run, baseline.CheckName, "completed", "failure")

		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix"}) {
			t.Errorf("admitted Stages = %q, want one repair and no review", stages)
		}
		ci := activationsOf(attempt, "ci")
		if len(ci) != 2 {
			t.Fatalf("ci activations = %+v, want two: ci counts against no budget", ci)
		}
		for _, activation := range ci {
			if activation.Outcome != "failed" {
				t.Errorf("ci activation %+v, want the outcome failed", activation)
			}
		}
		if attempt.Handoff.Activation != ci[1].ID {
			t.Errorf("Handoff %+v, want it to name the second ci activation, whose ci.failed was refused", attempt.Handoff)
		}
		refused := 0
		for _, event := range mustRead(t, read).Events {
			if event.Name == "ci.failed" && event.Refusal == repository.RefusalBudgetExhausted {
				refused++
			}
		}
		if refused != 1 {
			t.Errorf("refused ci.failed events = %d, want one", refused)
		}
		labels := issueLabelsOf(run)
		for _, want := range []string{"work:ci-limit", needsHumanLabel} {
			if !slices.Contains(labels, want) {
				t.Errorf("Issue labels = %q, want %s", labels, want)
			}
		}
		if slices.Contains(labels, waitingForCILabel) {
			t.Errorf("Issue labels = %q, want no wait label after the handoff", labels)
		}
		if got := developerComments(t, run, ciLimitComment); len(got) != 1 {
			t.Errorf("on_limit_exhausted comments = %q, want one", got)
		}
		if got := developerComments(t, run, handoffComment); len(got) != 1 {
			t.Errorf("on_handoff comments = %q, want one", got)
		}
	})
}

// Budgets are per Attempt (Q11): a successful CI run does not reset
// ci_fix's budget, as the legacy CI repair counter did (DIVERGENCES entry
// 17). With a budget of 1, a second CI failure after a review fix hands
// off, although CI passed in between.
func TestTheCIRepairBudgetIsNotResetBySuccess(t *testing.T) {
	t.Parallel()
	once := v4Replace(t, v4Workflow, "    max_activations_per_attempt: 3\n    triggers:\n      - omnigrex_event: ci.failed\n",
		"    max_activations_per_attempt: 1\n    triggers:\n      - omnigrex_event: ci.failed\n")
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(once))
		scriptProposal(run)
		scriptFixes(run, 2)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		reportCheck(t, run, baseline.CheckName, "completed", "failure")
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		reportCheck(t, run, baseline.CheckName, "completed", "failure")

		wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix", "review", "review_fix"}) {
			t.Errorf("admitted Stages = %q, want no second ci_fix after the success", stages)
		}
	})
}

// Without a timed_out outcome, a deadline that passes hands the Work Item
// off with cause CHECKS_TIMED_OUT (Q12), which the on_handoff hook
// presents.
func TestATimeoutWithoutATimedOutOutcomeHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		run.AdvanceClock(baseline.CIDeadline - baseline.CIPollInterval)
		run.Step()
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempt = %+v before the deadline, want it active", item.Attempts[0])
		}
		run.AdvanceClock(2 * baseline.CIPollInterval)
		run.Step()

		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffCause("CHECKS_TIMED_OUT"))
		if ci := activationsOf(attempt, "ci"); len(ci) != 1 || attempt.Handoff.Activation != ci[0].ID {
			t.Errorf("Handoff %+v, want it to name the ci activation", attempt.Handoff)
		}
		labels := issueLabelsOf(run)
		if !slices.Contains(labels, needsHumanLabel) || slices.Contains(labels, waitingForCILabel) {
			t.Errorf("Issue labels = %q, want Human Handoff without the wait label", labels)
		}
		if got := developerComments(t, run, handoffComment); len(got) != 1 {
			t.Errorf("on_handoff comments = %q, want one", got)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want no Turn after development", stages)
		}
	})
}

// With a timed_out outcome, a deadline that passes ends ci with it and runs
// its actions in order, here a comment and an event that routes to ci_fix;
// the repaired Change Proposal then passes CI and is reviewed.
func TestTimedOutRoutesThroughItsOutcome(t *testing.T) {
	t.Parallel()
	routed := v4Replace(t, v4Replace(t, v4Workflow,
		"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n",
		"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n      timed_out:\n        actions:\n          - github_comment: CI did not finish in time.\n          - omnigrex_event: ci.timed_out\n"),
		"      - omnigrex_event: ci.failed\n    outcomes:", "      - omnigrex_event: ci.failed\n      - omnigrex_event: ci.timed_out\n    outcomes:")
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(routed))
		scriptProposal(run)
		scriptFixes(run, 1)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		timedOut := proposalHead(t, run)
		run.SetCheckRun(timedOut, baseline.CheckName, "in_progress", "")
		run.AdvanceClock(baseline.CIDeadline + baseline.CIPollInterval)
		run.Step()

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix"}) {
			t.Fatalf("admitted Stages after the deadline = %q, want ci_fix", stages)
		}
		if got := developerComments(t, run, "CI did not finish in time."); len(got) != 1 {
			t.Errorf("timed_out comments = %q, want one", got)
		}
		fixes := profilePrompts(run, baseline.Developer)
		if len(fixes) != 2 || !strings.Contains(fixes[1], "Event ci.timed_out from Stage ci at head "+timedOut) || !strings.Contains(fixes[1], "after outcome timed_out") {
			t.Errorf("the ci_fix prompts = %q, want the ci.timed_out event of the timed-out head", fixes)
		}
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix", "review"}) {
			t.Fatalf("admitted Stages = %q, want review after the repaired head passed", stages)
		}
		item := mustRead(t, read)
		if item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		var outcomes []string
		for _, activation := range activationsOf(item.Attempts[0], "ci") {
			outcomes = append(outcomes, activation.Outcome)
		}
		if !slices.Equal(outcomes, []string{"timed_out", "passed"}) {
			t.Errorf("ci outcomes = %q, want timed_out, then passed", outcomes)
		}
	})
}

// requiredChecks makes the ci Stage of v4Workflow select the required status
// checks of the default branch instead of naming its checks (V4 decision 9).
const requiredChecks = "    checks: required\n"

// requiredRun starts a run of the CI gate with checks: required on a default
// branch that requires the checks ci and e2e: the Change Proposal is
// published and ci polls it.
func requiredRun(t *testing.T, target newTarget) *scenario.Run {
	t.Helper()
	required := v4Replace(t, v4Workflow, "    checks:\n      - name: ci\n", requiredChecks)
	run, maintainer, issue := v2Run(t, target, v3Files(required))
	run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName}, fakegithub.RequiredCheck{Context: "e2e"})
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	return run
}

// checks: required selects exactly the required status checks of the
// default branch's protection, read by the coordinator at each poll (Q10):
// every one of them must pass, and a check the protection does not require
// neither fails the gate nor holds it.
func TestRequiredChecksSelectExactlyTheProtectedChecks(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run := requiredRun(t, target)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.SetCheckRun(proposalHead(t, run), "e2e", "in_progress", "")
		run.SetCheckRun(proposalHead(t, run), "lint", "completed", "failure")
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Fatalf("admitted Stages while the required check e2e is pending = %q, want only development", stages)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, waitingForCILabel) {
			t.Errorf("Issue labels while e2e is pending = %q, want ci's wait label", labels)
		}

		reportCheck(t, run, "e2e", "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Fatalf("admitted Stages after every required check passed = %q, want review, whatever lint concluded", stages)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, "omnigrex:pr-ready") {
			t.Errorf("Issue labels = %q, want COMPLETED", labels)
		}
	})
}

// A failing required status check fails ci, and the ci_fix Turn gets it, and
// not the failing check the protection does not require, as its event's
// failing checks.
func TestAFailingRequiredCheckFailsTheGate(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run := requiredRun(t, target)
		scriptFixes(run, 1)
		failed := proposalHead(t, run)
		run.SetCheckRun(failed, baseline.CheckName, "completed", "success")
		run.SetCheckRun(failed, "lint", "completed", "failure")
		reportCheck(t, run, "e2e", "completed", "failure")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "ci_fix"}) {
			t.Fatalf("admitted Stages after the required check e2e failed = %q, want ci_fix", stages)
		}
		fixes := profilePrompts(run, baseline.Developer)
		if len(fixes) != 2 {
			t.Fatalf("Developer prompts = %d, want development and ci_fix", len(fixes))
		}
		for _, want := range []string{"Event ci.failed from Stage ci at head " + failed, "after outcome failed", "e2e", "failure"} {
			if !strings.Contains(fixes[1], want) {
				t.Errorf("the ci_fix prompt lacks %q:\n%s", want, fixes[1])
			}
		}
		if strings.Contains(fixes[1], "lint") {
			t.Errorf("the ci_fix prompt names lint, which the protection does not require:\n%s", fixes[1])
		}
	})
}
