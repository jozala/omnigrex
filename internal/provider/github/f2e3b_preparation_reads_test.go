package github_test

// Phase-two slice F2e-3b (r1 integrity nit 1): Turn preparation, which
// F2e-3b moves into the provider, costs the reads it cost in the core at
// 33591d5 (turns.go Prerequisites there): one Developer App credential, one
// default-branch resolution with it, and the credential redacted before the
// read. The review chain's totals are pinned by the scenario target's
// f2e3b_lookups_test.go.

import (
	"context"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// preparationGitHub is GitHub that resolves only the default branch, and
// records it.
type preparationGitHub struct {
	githubprovider.GitHub
	calls *[]string
}

func (github preparationGitHub) ResolveDefaultBranch(_ context.Context, credential, owner, repository string) (githubapi.DefaultBranch, error) {
	*github.calls = append(*github.calls, "default branch "+owner+"/"+repository+" with "+credential)
	return githubapi.DefaultBranch{Name: "main", CommitSHA: "2222222222222222222222222222222222222222"}, nil
}

func TestTurnPreparationReadsOneCredentialAndOneDefaultBranch(t *testing.T) {
	var calls []string
	config := completeConfig(t)
	config.GitHub = preparationGitHub{calls: &calls}
	config.Credential = func(_ context.Context, owner, repository string, id int64) (string, error) {
		calls = append(calls, "credential "+owner+"/"+repository)
		return "installation-token", nil
	}
	provider, err := githubprovider.New(config)
	if err != nil {
		t.Fatal(err)
	}
	reference := integration.WorkItemReference{ID: "work-item-1", Number: 1, Repository: githubprovider.Repository{ID: 9123, Owner: "acme", Name: "widgets"}, Issue: githubprovider.Issue{ID: 7001, Number: 1}}
	repository, err := provider.Repository(context.Background(), reference, func(secret string) {
		calls = append(calls, "redact "+secret)
	})
	if err != nil {
		t.Fatalf("Repository() error = %v", err)
	}
	want := []string{"credential acme/widgets", "redact installation-token", "default branch acme/widgets with installation-token"}
	if !slices.Equal(calls, want) {
		t.Errorf("Turn preparation reads = %q, want the base's %q", calls, want)
	}
	if repository.Credential != "installation-token" || repository.DefaultBranch != "main" || repository.DefaultRevision != "2222222222222222222222222222222222222222" {
		t.Errorf("Repository() = %+v, want the credential and the resolved default branch", repository)
	}
}
