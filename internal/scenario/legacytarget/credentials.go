package legacytarget

import (
	"context"
	"fmt"

	githubapi "github.com/jozala/omnigrex/internal/github"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/scenario"
)

// appJWT is the App JWT provider of one scenario App: the fake GitHub's JWT
// of the App, in place of the signer that cmd/omnigrex builds from the
// App's private key.
type appJWT struct {
	environment scenario.Environment
	slug        string
}

func (provider appJWT) AppJWT(context.Context) (string, error) {
	return provider.environment.GitHub.AppJWT(provider.slug), nil
}

// repositoryCredentials is the production repository installation
// credential provider of the scenario App slug, as cmd/omnigrex composes it
// with the App's exact required permissions. Its token cache reads the
// scenario clock, which also dates the fake's tokens, so cached tokens
// expire when the scenario clock passes their lifetime.
func repositoryCredentials(environment scenario.Environment, api *githubapi.APIClient, slug string, permissions githubapi.InstallationPermissions) (*githubapi.RepositoryInstallationCredentialProvider, error) {
	provider, err := githubapi.NewRepositoryInstallationCredentialProvider(appJWT{environment: environment, slug: slug}, api, permissions, environment.Clock)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: %s repository credentials: %w", slug, err)
	}
	return provider, nil
}

// roleCredentials are the Role repository credentials of the GitHub
// capability group: the Developer App's for the Developer authority and the
// Reviewer App's for the Reviewer authority, as cmd/omnigrex composes them.
type roleCredentials struct {
	developer, reviewer *githubapi.RepositoryInstallationCredentialProvider
}

func (credentials roleCredentials) DeveloperCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return credentials.developer.RepositoryCredential(ctx, repository.Owner, repository.Name)
}

func (credentials roleCredentials) ReviewerCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return credentials.reviewer.RepositoryCredential(ctx, repository.Owner, repository.Name)
}
