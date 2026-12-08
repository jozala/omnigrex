package github_test

import (
	"errors"
	"testing"

	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/workspace"
)

// The publication reconciler is required at construction: without it every
// recovery of publish_changes would fail as a dependency and escalate to
// Human Handoff, so a composition that forgets it must not start.
func TestNewProviderRequiresThePublicationReconciler(t *testing.T) {
	type providerGitHub struct{ mcpgithub.GitHubAPI }
	type providerCredentials struct {
		mcpgithub.RepositoryCredentials
	}
	type providerPublisher struct{ mcpgithub.WorkspacePublisher }
	type providerPublications struct {
		mcpgithub.PublicationReconciler
	}
	complete := mcpgithub.ProviderConfig{
		GitHub: providerGitHub{}, Credentials: providerCredentials{}, Publisher: providerPublisher{},
		Publications: providerPublications{}, Workflow: mcpgithub.LedgerWorkflowMutations{}, Policies: mcptest.HandoffPolicies(),
	}
	if provider, err := mcpgithub.NewProvider(complete); err != nil || provider == nil {
		t.Fatalf("NewProvider() with a complete composition = (%v, %v)", provider, err)
	}

	withoutPublications := complete
	withoutPublications.Publications = nil
	provider, err := mcpgithub.NewProvider(withoutPublications)
	if provider != nil || !errors.Is(err, mcpgithub.ErrInvalidProviderConfiguration) {
		t.Fatalf("NewProvider() without Publications = (%v, %v), want ErrInvalidProviderConfiguration", provider, err)
	}

	// A typed nil, such as an unset *workspace.Lifecycle, is no reconciler.
	withTypedNilPublications := complete
	withTypedNilPublications.Publications = (*workspace.Lifecycle)(nil)
	provider, err = mcpgithub.NewProvider(withTypedNilPublications)
	if provider != nil || !errors.Is(err, mcpgithub.ErrInvalidProviderConfiguration) {
		t.Fatalf("NewProvider() with typed nil Publications = (%v, %v), want ErrInvalidProviderConfiguration", provider, err)
	}
}

// A composition names the Role Policy under which the provider authorizes
// its tools; there is no default one.
func TestNewProviderRequiresTheRolePolicy(t *testing.T) {
	type providerGitHub struct{ mcpgithub.GitHubAPI }
	type providerCredentials struct {
		mcpgithub.RepositoryCredentials
	}
	type providerPublisher struct{ mcpgithub.WorkspacePublisher }
	type providerPublications struct {
		mcpgithub.PublicationReconciler
	}
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: providerGitHub{}, Credentials: providerCredentials{}, Publisher: providerPublisher{},
		Publications: providerPublications{}, Workflow: mcpgithub.LedgerWorkflowMutations{},
	})
	if provider != nil || !errors.Is(err, mcpgithub.ErrInvalidProviderConfiguration) {
		t.Fatalf("NewProvider() without Policies = (%v, %v), want ErrInvalidProviderConfiguration", provider, err)
	}
}
