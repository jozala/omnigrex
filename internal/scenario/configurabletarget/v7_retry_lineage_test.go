package configurabletarget_test

// Phase-two V7 fix round 1, integrity G5 (pin): the coordinator's retry
// continues the operation lineage of the Turn request it retries
// (TurnRequest.RetryOf), so the MCP ledger replays a mutation the failed
// Turn already made. A Developer Turn that opened the Change Proposal and
// then crashed is retried; the retry sends the same open_pr call, with the
// same operation identity, as an agent does when it does not know whether
// its call took effect, and gets the recorded Pull Request back: Omnigrex
// opens the Pull Request once, and the retry's declaration completes the
// Attempt.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestARetryReplaysTheMutationsOfTheTurnItRetries(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := deployedRun(t, target, workflowFile(developing), 1)
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Crash())
		run.Script(baseline.Developer,
			scriptedagent.Retry(),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settleForADay(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %+v, want the one Attempt COMPLETED by the retried Turn", item.Attempts)
		}
		if admissions := run.Effects().Admissions; len(admissions) != 2 {
			t.Errorf("admissions = %+v, want the crashed Turn and its retry", admissions)
		}
		opened := 0
		for _, mutation := range run.Effects().Mutations {
			if mutation.Actor == developerBot && mutation.Method == "POST" && mutation.Path == "/repos/acme/widgets/pulls" {
				opened++
			}
		}
		if opened != 1 {
			t.Errorf("the Developer App opened %d Pull Requests, want one: the retry replays open_pr", opened)
		}
		if pulls := run.Effects().GitHub.PullRequests; len(pulls) != 1 {
			t.Errorf("Pull Requests = %+v, want the one Change Proposal", pulls)
		}
		calls := run.AgentCalls()
		retried := 0
		for _, call := range calls {
			if call.Tool == "open_pr" && call.Status == scriptedagent.Succeeded {
				retried++
			}
		}
		if retried != 2 {
			t.Errorf("agent calls = %+v, want open_pr succeeding in the crashed Turn and, replayed, in its retry", calls)
		}
	})
}
