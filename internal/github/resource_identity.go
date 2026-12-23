package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// GitHub answers a request for a repository that was renamed, and for an Issue
// that was transferred, with a redirect to where it is now. The first is the
// same repository under another name, and the second another resource in another
// repository, whose people may not be those of this one. So nothing is sent on,
// or taken as the answer, before the repository's identity tells which it is.

// withoutRedirectedWrites is client, but leaves the redirect of a write to
// atNewName.
func withoutRedirectedWrites(client *http.Client) *http.Client {
	safe := *client
	follow := client.CheckRedirect
	safe.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		switch {
		case writes(via[0].Method):
			return http.ErrUseLastResponse
		case follow != nil:
			return follow(request, via)
		case len(via) >= 10:
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &safe
}

func writes(method string) bool { return method != http.MethodGet && method != http.MethodHead }

func redirects(response *http.Response) bool {
	return slices.Contains([]int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect}, response.StatusCode)
}

// atNewName is the write request of path, which GitHub answered with the redirect
// response, for the address that this names, if that is the same path of the same
// repository. A redirect to anything else is ErrOtherResource.
func (client *APIClient) atNewName(request *http.Request, response *http.Response, path, credential string) (*http.Request, error) {
	location, err := response.Location()
	if err != nil {
		return nil, fmt.Errorf("%w: a redirect without an address", ErrInvalidAPIResponse)
	}
	elsewhere := fmt.Errorf("%w: a write to %s was redirected to %s", ErrOtherResource, path, location.EscapedPath())
	segments := strings.SplitN(path, "/", 5)
	if len(segments) != 5 || segments[1] != "repos" {
		return nil, elsewhere
	}
	current, err := client.currentRepository(request.Context(), credential, "/repos/"+segments[2]+"/"+segments[3])
	if err != nil {
		return nil, err
	}
	target := location.Scheme + "://" + location.Host + location.EscapedPath()
	byName := fmt.Sprintf("/repos/%s/%s/%s", url.PathEscape(current.Owner), url.PathEscape(current.Name), segments[4])
	if location.RawQuery != "" || target != client.baseURL+repositoryPathByID(path, current.ID) && target != client.baseURL+byName {
		return nil, elsewhere
	}
	again := request.Clone(request.Context())
	again.URL, again.Host = location, ""
	if request.GetBody != nil {
		again.Body, err = request.GetBody()
	}
	return again, err
}

// currentRepository is the repository at path as it is named now.
func (client *APIClient) currentRepository(ctx context.Context, credential, path string) (InstallationRepository, error) {
	var response repositoryIdentityResponse
	if err := client.doJSON(ctx, http.MethodGet, path, credential, nil, &response); err != nil {
		return InstallationRepository{}, err
	}
	return parseRepositoryIdentity(response)
}

// isIssue reports with ErrOtherResource that address, which a response names, is
// not that of the Issue number of the repository, under the name that was asked
// for or its current one.
func (client *APIClient) isIssue(ctx context.Context, credential, owner, repository string, number int, address string) error {
	issue := fmt.Sprintf("/issues/%d", number)
	name := "/" + url.PathEscape(owner) + "/" + url.PathEscape(repository)
	if resourcePathMatches(address, name+issue) {
		return nil
	}
	if resourcePathMatches(address, issue) {
		current, err := client.currentRepository(ctx, credential, "/repos"+name)
		if err != nil && !errors.Is(err, ErrInvalidAPIResponse) {
			return err
		}
		if err == nil && resourcePathMatches(address, "/"+url.PathEscape(current.Owner)+"/"+url.PathEscape(current.Name)+issue) {
			return nil
		}
	}
	return fmt.Errorf("%w: it names %s", ErrOtherResource, address)
}
