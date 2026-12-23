package github

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// defaultBranchStage is main_checks, a github_checks Stage on the default
// branch with checks: all, with or without a timed_out outcome.
func defaultBranchStage(t *testing.T, timedOut bool) definition.Stage {
	t.Helper()
	outcomes := "      passed:\n        ends_attempt: true\n      failed:\n        ends_attempt: true\n"
	if timedOut {
		outcomes += "      timed_out:\n        ends_attempt: true\n"
	}
	content := `version: 1
stages:
  delivery:
    profile: developer
    instructions: Deliver the Issue.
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
` + outcomes
	parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(content))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	stage, _ := parsed.Stage("main_checks")
	return stage
}

const summaryHead = "abcabcabcabcabcabcabcabcabcabcabcabcabca"

// The summaries of checks: all name what failed as check runs, commit
// statuses, and check suites, never as selected checks, and a timeout names
// what already failed beside what was unfinished (M7-Q66, Q75, Q76).
func TestTheSummariesOfEveryCheckNameFailedAndUnfinishedChecks(t *testing.T) {
	stage := defaultBranchStage(t, true)
	failing := []FailingCheck{
		{Name: "deploy-smoke", Source: CheckSourceRun, ID: 7, Commit: summaryHead, Conclusion: "failure", URL: "https://github.com/acme/widgets/runs/7"},
		{Name: "docs/build", Source: CheckSourceStatus, ID: 8, Commit: summaryHead, Conclusion: "error"},
		{Name: "GitHub Actions", Source: checkSourceSuite, ID: 9, Commit: summaryHead, Conclusion: "startup_failure"},
	}
	failed := checksSummary(stage, summaryHead, checksRead{head: summaryHead, evaluation: Evaluation{Verdict: Failed, Failing: failing}})
	for _, want := range []string{
		"Checks failed on the default branch's head " + summaryHead + ".",
		" Check run deploy-smoke #7 on " + summaryHead + ": failure. Details: https://github.com/acme/widgets/runs/7",
		" Commit status docs/build #8 on " + summaryHead + ": error.",
		" Check suite #9 of GitHub Actions on " + summaryHead + ": startup_failure.",
	} {
		if !strings.Contains(failed, want) {
			t.Errorf("the failure summary %q lacks %q", failed, want)
		}
	}
	if strings.Contains(failed, "Selected") || strings.Contains(failed, "selected") {
		t.Errorf("the failure summary %q names selected checks, but checks: all selects none", failed)
	}

	timedOut := checksSummary(stage, summaryHead, checksRead{head: summaryHead, evaluation: Evaluation{
		Verdict: TimedOut, Failing: failing[:1], Unfinished: []string{"deploy-smoke-microsandbox (check run, in_progress)"},
	}})
	want := "The checks did not finish within 4h0m0s on the default branch's head " + summaryHead + "." +
		" Check run deploy-smoke #7 on " + summaryHead + ": failure. Details: https://github.com/acme/widgets/runs/7" +
		" Unfinished: deploy-smoke-microsandbox (check run, in_progress)."
	if timedOut != want {
		t.Errorf("the timeout summary = %q, want %q", timedOut, want)
	}
}

// A timeout of many checks stays within the bound with whole entries and
// says how many it omitted, counting the failed checks beyond those
// evaluated in detail (Evaluation.Omitted).
func TestABoundedTimeoutSummaryCountsWhatItOmitted(t *testing.T) {
	stage := defaultBranchStage(t, true)
	var unfinished []string
	for index := range 200 {
		unfinished = append(unfinished, fmt.Sprintf("deploy-job-with-a-long-name-%03d (check run, in_progress)", index))
	}
	evaluation := Evaluation{
		Verdict: TimedOut, Omitted: 3, Unfinished: unfinished,
		Failing: []FailingCheck{{Name: "deploy-smoke", Source: CheckSourceRun, ID: 7, Commit: summaryHead, Conclusion: "failure"}},
	}
	summary := checksSummary(stage, summaryHead, checksRead{head: summaryHead, evaluation: evaluation})
	if len(summary) > definition.MaxSummaryLength {
		t.Fatalf("the summary has %d bytes, more than %d", len(summary), definition.MaxSummaryLength)
	}
	listed := strings.Count(summary, " Unfinished: ")
	omitted := 200 - listed + 3
	if listed == 0 || listed == 200 || !strings.HasSuffix(summary, fmt.Sprintf(" %d more failed or unfinished checks omitted; read them with the CI tools.", omitted)) {
		t.Errorf("the summary lists %d of 200 unfinished checks and ends %q, want it to count the %d omitted", listed, summary[len(summary)-120:], omitted)
	}
	if !strings.Contains(summary, "Check run deploy-smoke #7") {
		t.Errorf("the summary %q drops the failed check", summary[:300])
	}
}

// Without a timed_out outcome, the deadline of a Stage on the default
// branch hands the Attempt off with a detail that names the evaluated head
// and the failed and unfinished checks, which no Change Proposal shows.
func TestADefaultBranchTimeoutHandoffNamesTheHeadAndTheChecks(t *testing.T) {
	stage := defaultBranchStage(t, false)
	started := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	request := integration.EvaluationRequest{Deadline: started.Add(4 * time.Hour), Now: func() time.Time { return started.Add(4 * time.Hour) }}
	read := checksRead{head: summaryHead, started: started, evaluation: Evaluation{
		Verdict:    TimedOut,
		Failing:    []FailingCheck{{Name: "deploy-smoke", Source: CheckSourceRun, ID: 7, Commit: summaryHead, Conclusion: "failure"}},
		Unfinished: []string{"deploy-smoke-microsandbox (check run, in_progress)"},
	}}
	evaluation := decide(stage, request, read, nil)
	if evaluation.Handoff == nil || evaluation.Handoff.Cause != repository.HandoffChecksTimedOut {
		t.Fatalf("decide() = %+v, want a CHECKS_TIMED_OUT handoff", evaluation)
	}
	detail := evaluation.Handoff.Detail
	for _, want := range []string{summaryHead, "Check run deploy-smoke #7", "Unfinished: deploy-smoke-microsandbox"} {
		if !strings.Contains(detail, want) {
			t.Errorf("the handoff detail %q lacks %q", detail, want)
		}
	}
	if len([]rune(detail)) > repository.MaxHandoffDetail {
		t.Errorf("the handoff detail has %d characters, more than %d", len([]rune(detail)), repository.MaxHandoffDetail)
	}
}
