package configurabletarget_test

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The repository records of a published plan (M6-Q5, M6-Q6, decision
// 0092), on each tier: the declaration keeps the Stage output as written
// with its redacted copy, the plan revision's number in the Work Item, and
// the default-branch commit its Turn investigated. The case of a Turn that
// refreshed the default branch is the GitHub provider's
// (internal/mcp/github), since these targets cannot refresh a workspace.
func TestPublishedPlanRecordsItsOutputAndRevision(t *testing.T) {
	t.Parallel()
	leaked := plan + "\n\nThe client reads the key " + scenario.ProviderAPIKey + "."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, planWorkflow)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, leaked))
		bind(run, maintainer, issue)
		wantBound(t, run)

		checkouts := run.AgentCheckouts()
		if len(checkouts) != 1 {
			t.Fatalf("Planner Turn checkouts = %q, want one", checkouts)
		}
		declared := plannedActivation(t, read)
		if declared.OutcomeOutput != leaked {
			t.Errorf("recorded output = %q, want the output as written %q", declared.OutcomeOutput, leaked)
		}
		if redacted := declared.RedactedOutcomeOutput; redacted == "" || strings.Contains(redacted, scenario.ProviderAPIKey) || !strings.Contains(redacted, "Link it from the README.") {
			t.Errorf("recorded redacted output = %q, want the output without the provider credential", redacted)
		}
		if declared.PlanRevision != 1 || declared.InvestigatedCommit != checkouts[0] {
			t.Errorf("recorded plan revision = (P%d, %q), want (P1, %q)", declared.PlanRevision, declared.InvestigatedCommit, checkouts[0])
		}
	})
}

// plannedActivation is the stored planning activation that declared
// planned.
func plannedActivation(t *testing.T, read workItemReader) repository.Activation {
	t.Helper()
	item, err := read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.Outcome == "planned" {
				return activation
			}
		}
	}
	t.Fatalf("the Work Item has no activation that declared planned: %+v", item.Attempts)
	return repository.Activation{}
}
