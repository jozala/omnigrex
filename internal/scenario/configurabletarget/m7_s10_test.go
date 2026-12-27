package configurabletarget_test

// M7 slice S10 (plan docs/plans/m7-dispatcher.md, section 3.14; M7-Q66,
// Q75, Q76): a github_checks Stage with on: default_branch evaluates the
// checks of the default branch's head, read when its activation starts,
// instead of the Change Proposal's, so a Work Item without a Change
// Proposal, such as a milestone, can run it. With checks: all it waits
// until every check suite on that head has completed and passes only when
// every check run and commit status succeeded. Its deadline may reach 6h.
// Its passed, failed, and timed_out outcomes start the next Stage, whose
// event input names the failing or unfinished checks. The scenarios run on
// every readable target (memory, and postgres in the integration tier) and
// are written from the plan before the implementation; the Definition
// rules they rely on are in internal/coordinator/definition/m7_s10_test.go.
//
// Scenarios:
//
//   - default-branch-checks-pass: the checks of the default branch's head
//     at the start of main_checks pass, while a commit that lands on the
//     default branch afterwards fails; main_checks passes and starts
//     acceptance with the passed result.
//   - default-branch-checks-fail-names-checks: a check run and a commit
//     status of the default branch's head fail; main_checks fails and
//     starts acceptance, whose event input names the failing checks and not
//     the passing ones.
//   - checks-all-waits-for-every-suite: main_checks waits while a check
//     suite is queued, and while one stays in progress although every check
//     run it has so far succeeded, as a GitHub Actions suite does until the
//     jobs chained through needs: have run; it passes once every suite has
//     completed.
//   - default-branch-deadline-allows-six-hours: with a deadline of 6h,
//     main_checks still waits just before 6h and decides timed_out after
//     it, which starts acceptance with the unfinished checks named.
//
// Readings of the plan these scenarios take:
//
//   - The Workflow is the end of the milestone template (plan section 3.11)
//     on its own: an agent Stage of the Developer Profile, here delivery,
//     stands in for the Dispatcher, whose done outcome all_resolved starts
//     main_checks; acceptance runs on the Planner Profile, as in the
//     template, whose accepted outcome of kind plan_published ends the
//     Attempt.
//   - The evaluated head reaches acceptance through its event input, as the
//     evaluated Change Proposal head does today (Q17); the scenarios look for
//     the head anywhere in the rendered event.
//   - The failing checks are decided only once every check suite has
//     completed, so the failure scenario completes every suite before the
//     poll that decides it.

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

// defaultBranchChecksWorkflow is the end of the milestone template (plan
// section 3.11): delivery's resolved outcome, of kind done, starts
// main_checks, a github_checks Stage on the default branch with checks: all
// and the template's deadline of 4h, whose passed, failed, and timed_out
// outcomes all start acceptance, which takes the result through its event
// input and ends the Attempt.
const defaultBranchChecksWorkflow = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  delivery:
    profile: developer
    instructions: Deliver the Issue and declare resolved once every part of it has merged.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      resolved:
        kind: done
        actions:
          - omnigrex_event: work.resolved
  main_checks:
    kind: github_checks
    on: default_branch
    checks: all
    deadline: 4h
    triggers:
      - omnigrex_event: work.resolved
    outcomes:
      passed:
        actions:
          - omnigrex_event: main.passed
      failed:
        actions:
          - omnigrex_event: main.failed
      timed_out:
        actions:
          - omnigrex_event: main.timed_out
  acceptance:
    profile: planner
    instructions: Check the default branch against the plan; report failing or unfinished checks as gaps.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: main.passed
      - omnigrex_event: main.failed
      - omnigrex_event: main.timed_out
    outcomes:
      accepted:
        kind: plan_published
        ends_attempt: true
`

// defaultBranchRun is a Run of a default-branch checks Workflow whose
// main_checks activation has started: the maintainer, the reader of its
// Work Item, and the default branch's head when main_checks started.
type defaultBranchRun struct {
	*scenario.Run
	maintainer fakegithub.User
	read       workItemReader
	head       string
}

// startDefaultBranchChecks binds the Issue to workflow on target, with
// delivery scripted to declare resolved without any Change Proposal and
// acceptance to accept, and checks that delivery's outcome started
// main_checks, which waits.
func startDefaultBranchChecks(t *testing.T, target readableTarget, workflow string) defaultBranchRun {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, map[string]string{".omnigrex/workflows/x.yaml": workflow, ".omnigrex/team/planner.md": plannerProfile})
	run.Script(baseline.Developer, scriptedagent.Finish("resolved", "Every part of the Issue has merged."))
	run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The default branch delivers the Issue.", "## Status\n\nDelivered and accepted."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if stages := admittedStages(run); !slices.Equal(stages, []string{"delivery"}) {
		t.Fatalf("admitted Stages = %q, want delivery, whose resolved outcome starts main_checks; none means the Definition with on: default_branch was refused", stages)
	}
	checks := activationsOf(mustRead(t, read).Attempts[0], "main_checks")
	if len(checks) != 1 || checks[0].State != repository.ActivationActive {
		t.Fatalf("main_checks activations = %+v, want one waiting for the checks of the default branch", checks)
	}
	return defaultBranchRun{Run: run, maintainer: maintainer, read: read, head: run.GitHub().DefaultBranchHead()}
}

// poll lets the next poll of main_checks run.
func (run defaultBranchRun) poll() {
	run.AdvanceClock(baseline.CIPollInterval)
	run.Step()
}

// wantWaiting checks that main_checks still waits: no Stage after delivery
// was admitted, and its one activation is active without an outcome.
func (run defaultBranchRun) wantWaiting(t *testing.T, while string) {
	t.Helper()
	if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"delivery"}) {
		t.Fatalf("admitted Stages %s = %q, want main_checks still waiting, so no acceptance", while, stages)
	}
	checks := activationsOf(mustRead(t, run.read).Attempts[0], "main_checks")
	if len(checks) != 1 || checks[0].State != repository.ActivationActive || checks[0].Outcome != "" {
		t.Fatalf("main_checks activations %s = %+v, want one still waiting", while, checks)
	}
}

// wantAcceptance checks that main_checks ended with outcome, which started
// acceptance, the Attempt's last Turn, whose event input carries event
// from main_checks after outcome, the evaluated head, and each of
// mentioned, and none of unmentioned; acceptance's outcome completed the
// Attempt without a Human Handoff. It returns acceptance's prompt.
func (run defaultBranchRun) wantAcceptance(t *testing.T, event, outcome string, mentioned, unmentioned []string) string {
	t.Helper()
	if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"delivery", "acceptance"}) {
		t.Fatalf("admitted Stages = %q, want acceptance after main_checks decided %s", stages, outcome)
	}
	item := mustRead(t, run.read)
	attempt := item.Attempts[0]
	if checks := activationsOf(attempt, "main_checks"); len(checks) != 1 || checks[0].Outcome != outcome {
		t.Errorf("main_checks activations = %+v, want one that ended with %s", checks, outcome)
	}
	if attempt.State != repository.AttemptCompleted {
		t.Errorf("Attempt = %+v, want COMPLETED by acceptance", attempt)
	}
	wantNoHumanHandoff(t, run.Run)
	prompts := profilePrompts(run.Run, planner)
	if len(prompts) != 1 {
		t.Fatalf("acceptance prompts = %q, want one", prompts)
	}
	prompt := prompts[0]
	for _, want := range append([]string{"Event " + event + " from Stage main_checks", "after outcome " + outcome, run.head}, mentioned...) {
		if !strings.Contains(prompt, want) {
			t.Errorf("the acceptance prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, unwanted := range unmentioned {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("the acceptance prompt names %q, want it left out:\n%s", unwanted, prompt)
		}
	}
	return prompt
}

// default-branch-checks-pass: main_checks evaluates the default branch's
// head as it was when its activation started, without any Change Proposal:
// a commit that lands on the default branch afterwards, whose checks fail,
// does not count. Once every check of the evaluated head succeeded,
// main_checks passes and starts acceptance with the passed result (M7-Q66,
// plan section 3.14).
func TestDefaultBranchChecksPass(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startDefaultBranchChecks(t, target, defaultBranchChecksWorkflow)
		run.SetCheckSuite(run.head, "CI", "in_progress", "")
		run.SetCheckRun(run.head, "check", "in_progress", "")
		run.poll()
		run.wantWaiting(t, "while the check of the default branch's head runs")

		later := run.CommitDefaultBranch(run.maintainer, map[string]string{"docs/later.md": "A change that landed after main_checks started.\n"})
		run.SetCheckSuite(later, "CI", "completed", "failure")
		run.SetCheckRun(later, "check", "completed", "failure")
		run.SetCommitStatus(later, "Website check", "failure", "")
		run.SetCheckRun(run.head, "check", "completed", "success")
		run.SetCheckSuite(run.head, "CI", "completed", "success")
		run.SetCommitStatus(run.head, "Website check", "success", "")
		run.poll()

		run.wantAcceptance(t, "main.passed", "passed", nil, []string{later})
	})
}

// default-branch-checks-fail-names-checks: a check run and a commit status
// of the default branch's head fail. main_checks fails and starts
// acceptance, whose event input names the failing checks, so the Planner
// can report them as gaps, and not the passing ones (M7-Q66, Q75).
func TestDefaultBranchChecksFailNamesChecks(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startDefaultBranchChecks(t, target, defaultBranchChecksWorkflow)
		run.SetCheckRun(run.head, "check", "completed", "success")
		run.SetCheckRun(run.head, "deploy-smoke", "completed", "failure")
		run.SetCheckSuite(run.head, "CI", "completed", "failure")
		run.SetCommitStatus(run.head, "Website check", "success", "")
		run.SetCommitStatus(run.head, "docs/build", "failure", "")
		run.poll()

		run.wantAcceptance(t, "main.failed", "failed", []string{"deploy-smoke", "docs/build"}, []string{"Website check"})
	})
}

// checks-all-waits-for-every-suite: with checks: all, main_checks waits
// until every check suite on the head has completed (M7-Q75): while a suite
// is queued without any check run, and while a suite stays in progress
// although every check run it has so far succeeded, as a GitHub Actions
// suite does until its jobs chained through needs: have run. Once every
// suite has completed and every check run and commit status succeeded, it
// passes.
func TestChecksAllWaitsForEverySuite(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startDefaultBranchChecks(t, target, defaultBranchChecksWorkflow)
		run.SetCheckRun(run.head, "check", "completed", "success")
		run.SetCheckSuite(run.head, "CI", "completed", "success")
		run.SetCommitStatus(run.head, "Website check", "success", "")
		run.SetCheckRun(run.head, "deploy-smoke", "completed", "success")
		run.SetCheckSuite(run.head, "Deploy", "in_progress", "")
		run.SetCheckSuite(run.head, "Nightly", "queued", "")
		for range 3 {
			run.poll()
		}
		run.wantWaiting(t, "while a suite is queued and another in progress")

		run.SetCheckRun(run.head, "nightly", "completed", "success")
		run.SetCheckSuite(run.head, "Nightly", "completed", "success")
		run.poll()
		run.wantWaiting(t, "while the Deploy suite, whose check runs so far succeeded, waits for its needs: jobs")

		run.SetCheckRun(run.head, "deploy-smoke-microsandbox", "completed", "success")
		run.SetCheckSuite(run.head, "Deploy", "completed", "success")
		run.poll()

		run.wantAcceptance(t, "main.passed", "passed", nil, nil)
	})
}

// default-branch-deadline-allows-six-hours: with on: default_branch, a
// deadline of 6h is accepted and kept: main_checks still waits just before
// 6h and decides timed_out once 6h have passed, which starts acceptance
// with the unfinished checks named, so the Planner can report them as gaps
// (M7-Q76, plan section 3.11).
func TestDefaultBranchDeadlineAllowsSixHours(t *testing.T) {
	t.Parallel()
	sixHours := strings.Replace(defaultBranchChecksWorkflow, "    deadline: 4h\n", "    deadline: 6h\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startDefaultBranchChecks(t, target, sixHours)
		run.SetCheckRun(run.head, "check", "completed", "success")
		run.SetCheckSuite(run.head, "CI", "completed", "success")
		run.SetCheckRun(run.head, "deploy-smoke-microsandbox", "in_progress", "")
		run.SetCheckSuite(run.head, "Deploy", "in_progress", "")
		run.AdvanceClock(6*time.Hour - 2*baseline.CIPollInterval)
		run.Step()
		run.wantWaiting(t, "just before the 6h deadline")

		run.AdvanceClock(3 * baseline.CIPollInterval)
		run.Step()

		run.wantAcceptance(t, "main.timed_out", "timed_out", []string{"deploy-smoke-microsandbox"}, nil)
	})
}
