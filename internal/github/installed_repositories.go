package github

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// InstalledRepositories lists the repositories that the App of appJWT is
// installed on, over all its installations. One that its owner suspended serves
// the App nothing, so its repositories are left out.
func (client *APIClient) InstalledRepositories(ctx context.Context, appJWT string) ([]InstallationRepository, error) {
	type installation struct {
		ID          int64      `json:"id"`
		SuspendedAt *time.Time `json:"suspended_at"`
	}
	var installations []installation
	if err := getPages(ctx, client, "/app/installations?per_page=100", appJWT, func(page []installation) {
		installations = append(installations, page...)
	}); err != nil {
		return nil, fmt.Errorf("list the installations of the GitHub App: %w", err)
	}
	var repositories []InstallationRepository
	for _, installation := range installations {
		if installation.SuspendedAt != nil {
			continue
		}
		reached, err := client.installationRepositories(ctx, appJWT, installation.ID)
		if err != nil {
			return nil, fmt.Errorf("list the repositories of the GitHub App installation %d: %w", installation.ID, err)
		}
		repositories = append(repositories, reached...)
	}
	return repositories, nil
}

// installationRepositories lists the repositories of one installation with a
// token of its own, which serves nothing else.
func (client *APIClient) installationRepositories(ctx context.Context, appJWT string, installationID int64) ([]InstallationRepository, error) {
	token, err := client.CreateInstallationToken(ctx, appJWT, installationID)
	if err != nil {
		return nil, err
	}
	type listing struct {
		Repositories []repositoryIdentityResponse `json:"repositories"`
	}
	var listed []repositoryIdentityResponse
	if err := getPages(ctx, client, "/installation/repositories?per_page=100", token.Token, func(page listing) {
		listed = append(listed, page.Repositories...)
	}); err != nil {
		return nil, err
	}
	repositories := make([]InstallationRepository, 0, len(listed))
	for _, response := range listed {
		repository, err := parseRepositoryIdentity(response)
		if err != nil {
			return nil, err
		}
		repositories = append(repositories, repository)
	}
	return repositories, nil
}

// getPages reads path and every page that follows it into take.
func getPages[Page any](ctx context.Context, client *APIClient, path, credential string, take func(Page)) error {
	seen := map[string]struct{}{}
	for path != "" {
		if _, repeated := seen[path]; repeated {
			return fmt.Errorf("%w: repeated pagination link", ErrInvalidAPIResponse)
		}
		seen[path] = struct{}{}
		var page Page
		header, err := client.doJSONWithHeaders(ctx, http.MethodGet, path, credential, nil, &page)
		if err != nil {
			return err
		}
		take(page)
		next := nextLink(header.Get("Link"))
		if next == "" {
			return nil
		}
		if path, err = client.paginationPath(next); err != nil {
			return err
		}
	}
	return nil
}
