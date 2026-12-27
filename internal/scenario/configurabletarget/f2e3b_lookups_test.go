package configurabletarget_test

// Phase-two slice F2e-3b (r1 integrity nit 1): read parity covers Turn
// preparation, which F2e-3b moves into the GitHub provider. The review
// chain runs two Turns; each still resolves the default branch once, and
// the chain resolves the Developer App's credential exactly as often as at
// 33591d5, measured there with this test and recorded here.

import (
	"context"
	"maps"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// countedDefaultBranch is GitHub whose default-branch resolutions are
// counted.
type countedDefaultBranch struct {
	githubprovider.GitHub
	counted *lookups
}

func (github countedDefaultBranch) ResolveDefaultBranch(ctx context.Context, credential, owner, repository string) (githubapi.DefaultBranch, error) {
	github.counted.add("default branch " + owner + "/" + repository)
	return github.GitHub.ResolveDefaultBranch(ctx, credential, owner, repository)
}

// countPreparation counts the Developer App's credential resolutions and
// the default-branch resolutions of the composition's provider.
func (counted *lookups) countPreparation(config *configurabletarget.Composition) {
	provider := &config.Provider
	credential := provider.Credential
	provider.Credential = func(ctx context.Context, owner, repository string, id int64) (string, error) {
		counted.add("developer credential " + owner + "/" + repository)
		return credential(ctx, owner, repository, id)
	}
	provider.GitHub = countedDefaultBranch{GitHub: provider.GitHub, counted: counted}
}

func TestTurnPreparationCostsTheBaseLookups(t *testing.T) {
	t.Parallel()
	counted := &lookups{counts: map[string]int{}}
	run, maintainer, issue := composedRun(t, &composition{configure: counted.countPreparation}, workflowFile(reviewWorkflow))
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	if turns := len(run.AgentTurns()); turns != 2 {
		t.Fatalf("Turns = %d, want development's and review's", turns)
	}

	// Measured at 33591d5: one default-branch resolution per Turn. The
	// Change Proposal of a review outcome is read with the Developer App's
	// credential since its evidence is the record (UI-Q25).
	want := map[string]int{"default branch acme/widgets": 2, "developer credential acme/widgets": 15}
	if got := counted.snapshot(); !maps.Equal(got, want) {
		t.Errorf("Turn preparation lookups of the review chain = %v, want exactly the base's %v", got, want)
	}
}
