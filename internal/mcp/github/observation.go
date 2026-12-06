package github

import (
	"context"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
)

// PublishedHead is the head that this Turn's own publications reached, or the
// bound head before any publication.
func (provider *Provider) PublishedHead(scope mcp.ToolScope) string {
	return provider.currentPublishedHead(TurnScopeOf(scope))
}

// PublishedPullRequest is the Pull Request that this Turn's own publications
// opened or restored, if any. It never rebinds the Turn's authority.
func (provider *Provider) PublishedPullRequest(scope mcp.ToolScope) *PullRequestScope {
	return provider.currentPullRequest(TurnScopeOf(scope))
}

// Observation reads GitHub under the credential authority that the Role
// Policy selects for one invocation's tool. It never exposes the credential.
type Observation struct {
	provider   *Provider
	credential string
	repository RepositoryScope
}

func (*Observation) String() string   { return "GitHub observation" }
func (*Observation) GoString() string { return "github.Observation{<credential redacted>}" }

// Observe acquires a fresh credential for invocation's tool. It fails with
// mcp.ErrToolDependency when no credential is available.
func (provider *Provider) Observe(ctx context.Context, invocation mcp.Invocation) (*Observation, error) {
	scope := TurnScopeOf(invocation.Scope)
	credential, err := provider.credential(ctx, invocation.Name, scope.Role, scope.Repository)
	if err != nil {
		return nil, mcp.ErrToolDependency
	}
	return &Observation{provider: provider, credential: credential, repository: scope.Repository}, nil
}

// PullRequest reads one Pull Request of the scoped repository. A failure is a
// definite, safe observation failure.
func (observation *Observation) PullRequest(ctx context.Context, number int64) (githubapi.PullRequest, error) {
	pullRequest, err := observation.provider.github.GetPullRequest(ctx, observation.credential, observation.repository.Owner, observation.repository.Name, int(number))
	if err != nil {
		return githubapi.PullRequest{}, githubObservationFailure(err)
	}
	return pullRequest, nil
}

// PullRequestReviews lists the reviews of one Pull Request of the scoped
// repository. A failure is a definite, safe observation failure.
func (observation *Observation) PullRequestReviews(ctx context.Context, number int64) ([]githubapi.Review, error) {
	reviews, err := observation.provider.github.ListPullRequestReviews(ctx, observation.credential, observation.repository.Owner, observation.repository.Name, int(number))
	if err != nil {
		return nil, githubObservationFailure(err)
	}
	return reviews, nil
}
