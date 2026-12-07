package legacytarget

import (
	"context"
	"fmt"

	githubapi "github.com/jozala/omnigrex/internal/github"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// appCredentials is the repository installation credential provider of one
// scenario App: each call mints a fresh installation token of the App from
// the fake GitHub, only for the scenario repository. Fresh tokens never
// expire within a step, whatever the scenario clock says.
type appCredentials struct {
	github *fakegithub.Server
	api    *githubapi.APIClient
	slug   string
}

func (credentials appCredentials) RepositoryCredential(ctx context.Context, owner, repository string) (string, error) {
	if owner != scenario.Owner || repository != scenario.Repository {
		return "", fmt.Errorf("legacytarget: no installation of %s on repository %s/%s", credentials.slug, owner, repository)
	}
	app, found := credentials.github.App(credentials.slug)
	if !found {
		return "", fmt.Errorf("legacytarget: unknown App %q", credentials.slug)
	}
	minted, err := credentials.api.CreateInstallationToken(ctx, credentials.github.AppJWT(credentials.slug), app.InstallationID)
	if err != nil {
		return "", err
	}
	return minted.Token, nil
}

// roleCredentials are the Role repository credentials of the GitHub
// capability group: the Developer App's for the Developer authority and the
// Reviewer App's for the Reviewer authority, as cmd/omnigrex composes them.
type roleCredentials struct {
	developer, reviewer appCredentials
}

func (credentials roleCredentials) DeveloperCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return credentials.developer.RepositoryCredential(ctx, repository.Owner, repository.Name)
}

func (credentials roleCredentials) ReviewerCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return credentials.reviewer.RepositoryCredential(ctx, repository.Owner, repository.Name)
}
