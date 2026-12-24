package configurabletarget_test

// Phase-two slice F2e-3a (F2e-2 r3 integrity nit 2): the base-reads parity
// of TestEveryOccurrenceCostsTheBaseReads, extended to the provider's
// lookups that only a Turn's review evidence makes. F2e-3a moves the review
// evidence, its watermark, and the Reviewer App's credential and login into
// the provider; the review chain still resolves each of the provider's
// lookups exactly as often as at b06c474, measured there with this test and
// recorded here.

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// lookups counts the provider's resolutions of the Omnigrex Apps' bot
// logins, the Developer and Reviewer Apps' logins, and the Reviewer App's
// credential.
type lookups struct {
	mutex  sync.Mutex
	counts map[string]int
}

func (counted *lookups) add(name string) {
	counted.mutex.Lock()
	defer counted.mutex.Unlock()
	counted.counts[name]++
}

func (counted *lookups) snapshot() map[string]int {
	counted.mutex.Lock()
	defer counted.mutex.Unlock()
	return maps.Clone(counted.counts)
}

func (counted *lookups) count(config *configurabletarget.Composition) {
	provider := &config.Provider
	apps, developer, reviewer, credential := provider.Apps, provider.DeveloperLogin, provider.ReviewerLogin, provider.ReviewerCredential
	provider.Apps = func(ctx context.Context) ([]string, error) {
		counted.add("apps")
		return apps(ctx)
	}
	provider.DeveloperLogin = func(ctx context.Context) (string, error) {
		counted.add("developer login")
		return developer(ctx)
	}
	provider.ReviewerLogin = func(ctx context.Context) (string, error) {
		counted.add("reviewer login")
		return reviewer(ctx)
	}
	provider.ReviewerCredential = func(ctx context.Context, owner, repository string, id int64) (string, error) {
		counted.add("reviewer credential " + owner + "/" + repository)
		return credential(ctx, owner, repository, id)
	}
}

func TestTheReviewChainCostsTheBaseLookups(t *testing.T) {
	t.Parallel()
	counted := &lookups{counts: map[string]int{}}
	run, maintainer, issue := composedRun(t, &composition{configure: counted.count}, workflowFile(reviewWorkflow))
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)

	// Measured at b06c474.
	want := map[string]int{"apps": 1, "developer login": 1, "reviewer login": 1, "reviewer credential acme/widgets": 1}
	if got := counted.snapshot(); !maps.Equal(got, want) {
		names := slices.Sorted(maps.Keys(got))
		t.Errorf("lookups of the review chain = %v (%q), want exactly the base's %v", got, names, want)
	}
}
