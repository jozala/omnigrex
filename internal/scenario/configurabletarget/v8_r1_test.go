package configurabletarget_test

// V8 fix round 1 (findings in the V8 r1 integrity and correctness reviews,
// orchestrator decisions of 2026-12-11):
//
//   - The MCP gateway removes U+0000 from a tool call's arguments once,
//     before reservation and execution, so a call with NUL is recorded and
//     executed identically on memory and PostgreSQL, and a complete_stage
//     summary with NUL is accepted and sanitized on both.
//   - The resumed Turn's prompt carries the redacted Handoff detail (LL3).
//   - An on_handoff comment without include_handoff_cause stays its text.
//   - The on_handoff action context of a BLOCKED Handoff carries the blocked
//     outcome's name and kind (plan 3.8: every action receives the source
//     outcome's name and kind).

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// A tool call whose arguments carry NUL, and its replay under the same
// operation, run once on every store: the comment GitHub receives and the
// request the ledger recorded are the call without NUL, so the replay is the
// recorded request. The NUL summary of complete_stage is accepted and stored
// sanitized.
func TestAToolCallWithNULIsRecordedAndExecutedWithoutItOnEveryStore(t *testing.T) {
	t.Parallel()
	const (
		body    = "Ready\x00 for\x00 review."
		summary = "Added\x00 the greeting."
	)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		run.Script(baseline.Developer,
			scriptedagent.Comment(body),
			scriptedagent.Retry(),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, summary))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		for index, call := range run.AgentCalls() {
			if call.Status != "succeeded" {
				t.Errorf("agent call %d %s = %s: %s, want every call accepted", index, call.Tool, call.Status, run.AgentResults()[index])
			}
		}
		comments := developerComments(t, run, "review.")
		if len(comments) != 1 || !strings.Contains(comments[0], "Ready for review.") || strings.ContainsRune(comments[0], 0) {
			t.Errorf("Developer App comments = %q, want one, the body without NUL, for the call and its replay", comments)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 {
			t.Fatalf("Attempts = %+v, want one activation", item.Attempts)
		}
		if stored := item.Attempts[0].Activations[0].OutcomeSummary; stored != "Added the greeting." {
			t.Errorf("stored summary = %q, want the summary without NUL", stored)
		}
	})
}

// LL3: a resumed Turn reads the Human Handoff record without the
// deployment's credentials: the detail of a BLOCKED Handoff, which quotes
// the blocked summary, reaches the resumed prompt redacted.
func TestTheResumedPromptCarriesTheRedactedHandoffDetail(t *testing.T) {
	t.Parallel()
	blocking := walkingSkeleton + "      blocked:\n        kind: blocked\n"
	prompts := handoffPrompt(t, blocking, func(played scenarioRun) {
		played.run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomeBlocked, secretSummary))
		played.run.AddLabel(played.maintainer, played.issue, bindingLabelX)
		played.run.Step()
	}, nil)
	resumed := prompts[len(prompts)-1]
	if !strings.Contains(resumed, string(repository.HandoffBlocked)) || !strings.Contains(resumed, "from the environment.") {
		t.Errorf("resumed Turn's prompt:\n%s\nwant the BLOCKED Handoff record with its detail", resumed)
	}
	if strings.Contains(resumed, scenario.ProviderAPIKey) {
		t.Errorf("resumed Turn's prompt:\n%s\nholds the provider credential, want the redacted Handoff detail", resumed)
	}
}

// Q14: include_handoff_cause is an opt-in. An on_handoff comment without
// it, in scalar or object form, is its text alone, whatever caused the
// Human Handoff; with include_agent_output alone it appends the blocked
// summary as quoted text, not the Handoff detail, and no explanation of the
// cause.
func TestAnOnHandoffCommentWithoutTheCauseOptionStaysItsText(t *testing.T) {
	t.Parallel()
	blocked := walkingSkeleton + "      blocked:\n        kind: blocked\n"
	for name, definition := range map[string]string{
		"scalar":      strings.Replace(blocked, "version: 1\n", "version: 1\non_handoff:\n  - github_comment: "+handoffComment+"\n", 1),
		"object form": onHandoffWith(blocked),
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(definition))
				run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantBound(t, run)
				settle(run)

				if body := onlyComment(t, run, handoffComment); body != handoffComment {
					t.Errorf("on_handoff comment = %q, want its text alone without include_handoff_cause", body)
				}
			})
		})
	}
	t.Run("agent output alone", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(onHandoffWith(blocked, includeOutput)))
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)

			body := onlyComment(t, run, handoffComment)
			var quoted []string
			for _, line := range strings.Split(strings.TrimSpace(strings.TrimPrefix(body, handoffComment)), "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				if !strings.HasPrefix(line, ">") {
					// A lead-in to the agent output is presentation; an
					// explanation of the cause names the blocked declaration
					// or its Stage.
					if lower := strings.ToLower(line); strings.Contains(lower, "block") || strings.Contains(lower, "development") {
						t.Errorf("on_handoff comment line %q explains the cause, want none without include_handoff_cause", line)
					}
					continue
				}
				quoted = append(quoted, strings.TrimSpace(strings.TrimPrefix(line, ">")))
			}
			if got := strings.Join(quoted, "\n"); got != blockedReason {
				t.Errorf("quoted agent output = %q, want the blocked summary %q alone", got, blockedReason)
			}
		})
	})
}

// Plan 3.8: the on_handoff actions of a BLOCKED Handoff receive the source
// outcome, the blocked declaration, with its name and kind.
func TestTheBlockedHandoffContextNamesTheBlockedOutcome(t *testing.T) {
	t.Parallel()
	run, spy, bind := spiedRun(t, workflowFile(v8BlockedWorkflow))
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
	bind()
	run.Step()
	wantBound(t, run)
	settle(run)

	wantContext(t, "the on_handoff comment of a BLOCKED Handoff", spy.request(t, githubprovider.ActionComment, handoffComment), map[string]string{
		"Context.HandoffCause": string(repository.HandoffBlocked),
		"Context.Outcome":      baseline.OutcomeBlocked,
		"Context.OutcomeKind":  "blocked",
	})
}
