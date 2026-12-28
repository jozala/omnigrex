package configurabletarget_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func ancestorWorkflow() string {
	return strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", "    checks: required\n", 1)
}

// The scenario publishes normally, then retains GitHub's actual merge object
// while advancing the base through repository history. Every poll uses the real
// API client, including immutable-SHA ancestry comparison and both race fences.
func retainedCI(t *testing.T, target sharedTarget, workflow string) (*scenario.Run, fakegithub.User, workItemReader, string, string, string, string) {
	t.Helper()
	run, maintainer, issue, _, read, _ := sharedRun(t, target, v3Files(workflow))
	run.ProtectBranch("main", fakegithub.RequiredCheck{Context: "check"}, fakegithub.RequiredCheck{Context: "Website check"})
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "Selected CI passed."))
	run.Script(baseline.Developer, scriptedagent.Hang())
	head, base := proposalHead(t, run), run.GitHub().DefaultBranchHead()
	merge, err := run.GitHub().TestMergeSHA(pullRequest)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.GitHub().RetainTestMerge(pullRequest); err != nil {
		t.Fatal(err)
	}
	tip, err := run.GitHub().CommitDefaultBranch(maintainer, map[string]string{"base-advance.txt": "new base\n"})
	if err != nil {
		t.Fatal(err)
	}
	return run, maintainer, read, head, base, tip, merge
}

func TestAncestorBaseCIUsesSharedSelectedEvidence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, target, status, conclusion, outcome string }{
		{"head green", "head", "completed", "success", "passed"},
		{"merge-only green", "merge", "completed", "success", "passed"},
		{"merge neutral", "merge", "completed", "neutral", "passed"},
		{"merge skipped", "merge", "completed", "skipped", "passed"},
		{"head failure", "head", "completed", "failure", "failed"},
		{"merge failure", "merge", "completed", "failure", "failed"},
		{"merge pending", "merge", "queued", "", ""},
		{"missing", "none", "", "", ""},
		{"unreadable results", "unreadable", "completed", "success", ""},
		{"new pending merge supersedes head success", "pending merge", "completed", "success", ""},
		{"new pending head supersedes merge failure", "pending head", "completed", "failure", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onSharedTargets(t, func(t *testing.T, target sharedTarget) {
				run, _, read, head, _, tip, merge := retainedCI(t, target, ancestorWorkflow())
				deadline := activeChecks(t, mustRead(t, read)).Checks.Deadline
				commit := head
				if tc.target == "merge" || tc.target == "pending head" {
					commit = merge
				}
				if tc.target != "none" {
					for _, name := range []string{"check", "Website check"} {
						run.SetCheckRun(commit, name, tc.status, tc.conclusion)
					}
				}
				if tc.target == "unreadable" {
					run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/commits/" + head + "/check-runs", Status: 403, Times: -1})
				}
				if strings.HasPrefix(tc.target, "pending ") {
					other := merge
					if tc.target == "pending head" {
						other = head
					}
					for _, name := range []string{"check", "Website check"} {
						run.SetCheckRun(other, name, "queued", "")
					}
				}
				run.AdvanceClock(baseline.CIPollInterval)
				if run.ShiftsStoredTimes() {
					deadline = deadline.Add(-baseline.CIPollInterval)
				}
				run.Step()
				ci := activeChecks(t, mustRead(t, read))
				if ci.Outcome != tc.outcome || !ci.Checks.Deadline.Equal(deadline) {
					t.Fatalf("ci=%+v, want %q at original deadline", ci, tc.outcome)
				}
				if ci.Checks.Head != head || proposalHead(t, run) != head {
					t.Fatal("CI changed the published head")
				}
				current, err := run.GitHub().TestMergeSHA(pullRequest)
				if err != nil || current != merge || run.GitHub().DefaultBranchHead() != tip {
					t.Fatal("fixture did not retain the old merge")
				}
				if tc.outcome == "passed" && !slices.Contains(admittedStages(run), "review") {
					t.Fatal("passing CI did not activate its normal successor")
				}
				if tc.outcome == "failed" && !slices.Contains(admittedStages(run), "ci_fix") {
					t.Fatal("failing CI did not activate repair")
				}
			})
		})
	}
}

func mappingLogs(observed *configurabletarget.Intake) []configurabletarget.LogRecord {
	var logs []configurabletarget.LogRecord
	for _, log := range observed.CoordinatorLogs() {
		if log.Attrs["waiting_reason"] != "" {
			logs = append(logs, log)
		}
	}
	return logs
}

func TestAncestorMappingWaitExplainsTimeoutAndRecovery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"handoff", "timed_out", "recovery", "reason change", "resume", "cleared at timeout"} {
		t.Run(mode, func(t *testing.T) {
			onSharedTargets(t, func(t *testing.T, target sharedTarget) {
				observed := &configurabletarget.Intake{}
				captured := func(t *testing.T, _ *configurabletarget.Intake) (scenario.TargetFactory, shared) {
					return target(t, observed)
				}
				workflow := ancestorWorkflow()
				if mode == "timed_out" {
					workflow = strings.Replace(workflow, "      failed:\n        actions:\n          - omnigrex_event: ci.failed\n", "      failed:\n        actions:\n          - omnigrex_event: ci.failed\n      timed_out:\n        ends_attempt: true\n", 1)
				}
				run, maintainer, read, head, base, tip, merge := retainedCI(t, captured, workflow)
				for _, name := range []string{"check", "Website check"} {
					run.SetCheckRun(head, name, "completed", "success")
				}
				const private = "secret-token <script> upstream diagnostic"
				times := -1
				if mode == "recovery" || mode == "reason change" || mode == "cleared at timeout" {
					times = 2
				}
				if mode == "resume" {
					times = 3
				}
				hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/compare/" + base + "..." + tip, Status: 403, Message: private, Times: times})
				deadline := activeChecks(t, mustRead(t, read)).Checks.Deadline
				advance := func(d time.Duration) {
					run.AdvanceClock(d)
					if run.ShiftsStoredTimes() {
						deadline = deadline.Add(-d)
					}
				}
				for range 2 {
					advance(baseline.CIPollInterval)
					run.Step()
				}
				if hits() != 2 {
					t.Fatalf("comparison hits=%d", hits())
				}
				logs := mappingLogs(observed)
				if len(logs) != 1 {
					t.Fatalf("mapping logs=%+v, want initial log without repeated warning", logs)
				}
				log := logs[0]
				for _, key := range []string{"work_item", "activation", "stage", "head"} {
					if log.Attrs[key] == "" {
						t.Errorf("missing log context %s", key)
					}
				}
				reason := log.Attrs["waiting_reason"]
				if !strings.Contains(reason, "ancestry_unavailable") || !strings.Contains(reason, tip) || strings.Contains(reason, private) || log.Attrs["head"] != head {
					t.Fatalf("unsafe or unhelpful log: %+v", log)
				}
				if activeChecks(t, mustRead(t, read)).Outcome != "" {
					t.Fatal("green head bypassed unusable mapping")
				}
				if mode == "reason change" {
					if err := run.GitHub().SetMergeability(pullRequest, "unknown"); err != nil {
						t.Fatal(err)
					}
					for range 2 {
						advance(baseline.CIPollInterval)
						run.Step()
					}
					logs = mappingLogs(observed)
					if len(logs) != 2 || !strings.Contains(logs[1].Attrs["waiting_reason"], "mergeability_pending") {
						t.Fatalf("reason changes hidden: %+v", logs)
					}
					if err := run.GitHub().SetMergeability(pullRequest, "clean"); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "recovery" || mode == "reason change" {
					advance(baseline.CIPollInterval)
					run.Step()
					ci := activeChecks(t, mustRead(t, read))
					if ci.Outcome != "passed" || !ci.Checks.Deadline.Equal(deadline) || strings.Contains(string(ci.Checks.State), "ancestry_unavailable") {
						t.Fatalf("recovery=%+v", ci)
					}
					return
				}
				if mode == "cleared at timeout" {
					run.SetCheckRun(head, "check", "queued", "")
				}
				// Deliberately pass the absolute deadline, not a restarted grace.
				advance(time.Hour)
				run.Step()
				item := mustRead(t, read)
				var detail string
				if mode == "timed_out" {
					ci := activeChecks(t, item)
					if ci.Outcome != "timed_out" {
						t.Fatalf("ci=%+v", ci)
					}
					detail = ci.OutcomeSummary
				} else {
					detail = wantHandoff(t, item, repository.HandoffChecksTimedOut).Handoff.Detail
				}
				if mode == "cleared at timeout" {
					if strings.Contains(detail, "ancestry_unavailable") || strings.Contains(detail, "CI mapping") {
						t.Fatalf("obsolete mapping blocker: %s", detail)
					}
				} else if !strings.Contains(detail, reason) || strings.Contains(detail, private) {
					t.Fatalf("timeout=%q, want safe mapping reason %q", detail, reason)
				}
				if !activeChecks(t, item).Checks.Deadline.Equal(deadline) {
					t.Fatal("mapping wait extended deadline")
				}
				if mode == "resume" {
					run.AddLabel(maintainer, 1, legacyStartLabel)
					run.Step()
					item = mustRead(t, read)
					if len(item.Attempts) != 2 || !slices.Equal(outcomesOf(item.Attempts[1], "ci"), []string{"passed"}) {
						t.Fatalf("resumed CI=%s", described(item.Attempts))
					}
					retained, err := run.GitHub().TestMergeSHA(pullRequest)
					if err != nil || retained != merge || proposalHead(t, run) != head {
						t.Fatal("resume required a new head or merge")
					}
				}
			})
		})
	}
}
