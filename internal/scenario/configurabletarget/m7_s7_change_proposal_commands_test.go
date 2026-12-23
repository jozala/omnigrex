package configurabletarget_test

// M7 slice S7: commands start checks and merge Stages of the Change
// Proposal: a checks Stage decides after the
// head moves and hands off on a closed Change Proposal, and a merge merges
// the approved head (M7-Q25, Q66). These sit under S7 because its first
// review round added them: they guard the path by which an evaluated Stage
// that starts without a revision reads its own head
// (ChecksEvaluation.ProviderHead), which the publish Stage shares.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// commandStartedChecks is v4Workflow whose CI gate a command on the Change
// Proposal starts, rather than the published Change Proposal.
func commandStartedChecks(t *testing.T) string {
	t.Helper()
	workflow := v4Replace(t, v4Workflow, `        actions:
          - omnigrex_event: proposal.published
`, "")
	return v4Replace(t, workflow, `      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
`, `      - omnigrex_event: fix.published
      - omnigrex_action: checks
        description: Runs checks.
`)
}

// A github_checks Stage on the Change Proposal that a command, which
// carries no revision, starts in an active Attempt evaluates the live head
// and still decides when that head moves while it polls (M7-Q25, Q66).
func TestACommandStartedChecksStageDecidesAfterTheHeadMoves(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(commandStartedChecks(t)))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		old := proposalHead(t, run)
		run.Comment(maintainer, pullRequest, "/omnigrex checks")
		run.Step()
		run.SetCheckRun(old, baseline.CheckName, "in_progress", "")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		for range 3 {
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()
		}
		run.SetCheckRun(moved, baseline.CheckName, "completed", "success")
		for range 3 {
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()
		}
		item := mustRead(t, read)
		last := item.Attempts[len(item.Attempts)-1]
		if outcomes := outcomesOf(last, "ci"); len(outcomes) != 1 || outcomes[0] != "passed" {
			t.Errorf("ci outcomes = %q in %s, want passed on the moved head", outcomes, described(item.Attempts))
		}
	})
}

// A github_merge Stage that an Issue command starts in an active Attempt,
// with no revision, merges the head the Reviewer approved (M7-Q25, Q26).
func TestAnIssueCommandStartsAMergeOfTheApprovedHead(t *testing.T) {
	t.Parallel()
	workflow := strings.Replace(mergeWorkflow, `        kind: review_approved
        actions:
          - omnigrex_event: review.approved
`, `        kind: review_approved
`, 1)
	workflow = strings.Replace(workflow, `    triggers:
      - omnigrex_event: review.approved
`, `    triggers:
      - omnigrex_action: merge
        description: Runs merge.
`, 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(workflow))
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if merged := merges(run); len(merged) != 0 {
			t.Fatalf("merge calls before the command = %+v, want none", merged)
		}
		omnigrexCommand(run, maintainer, issue, "merge")
		wantMergedAt(t, run, *approved)
		attempt := wantCompleted(t, run, read)
		if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
	})
}

// A command on the Change Proposal that starts its github_checks Stage in
// an active Attempt and is read after the Change Proposal closed hands off
// with CHANGE_PROPOSAL_CHANGED rather than evaluate forever (M7-Q25, Q66). A
// command after the closure starts nothing (UI-Q12, m8_s4_r1_test.go).
func TestACommandStartedChecksStageOnAClosedChangeProposalHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(commandStartedChecks(t)))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.Comment(maintainer, pullRequest, "/omnigrex checks")
		run.Step()
		if ci := activationsOf(mustRead(t, read).Attempts[0], "ci"); len(ci) != 1 || ci[0].State != repository.ActivationActive {
			t.Fatalf("ci activations = %+v, want one active before the Change Proposal closes", ci)
		}
		run.ClosePullRequest(maintainer, pullRequest)
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		last := item.Attempts[len(item.Attempts)-1]
		if last.State != repository.AttemptHumanHandoff || last.Handoff == nil || last.Handoff.Cause != repository.HandoffChangeProposalChanged {
			t.Errorf("Attempts = %s, Handoff %+v, want a Human Handoff with cause CHANGE_PROPOSAL_CHANGED", described(item.Attempts), last.Handoff)
		}
	})
}
