package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CanDecideWorkItem checks current repository permission for the exact actor,
// rather than treating Issue authorship or an event's author_association as authority.
func (client *APIClient) CanDecideWorkItem(ctx context.Context, credential, owner, repository, login string, actorID int64) (bool, error) {
	if err := validateRepository(owner, repository); err != nil {
		return false, err
	}
	if actorID <= 0 || strings.TrimSpace(login) == "" || strings.ContainsAny(login, "/\\\x00") {
		return false, ErrInvalidAPIResponse
	}
	path := fmt.Sprintf("/repos/%s/%s/collaborators/%s/permission", url.PathEscape(owner), url.PathEscape(repository), url.PathEscape(login))
	var response struct {
		Permission string `json:"permission"`
		User       struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		} `json:"user"`
	}
	if _, err := client.doJSONWithHeaders(ctx, http.MethodGet, path, credential, nil, &response); err != nil {
		var apiError *APIError
		if errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	if response.User.ID != actorID || !strings.EqualFold(response.User.Login, login) {
		return false, ErrInvalidAPIResponse
	}
	return response.Permission == "write" || response.Permission == "maintain" || response.Permission == "admin", nil
}

// The repository roles, from the lowest: GitHub's role_name for the
// built-in roles, and RoleNone for an account that is no collaborator.
const (
	RoleNone     = "none"
	RoleRead     = "read"
	RoleTriage   = "triage"
	RoleWrite    = "write"
	RoleMaintain = "maintain"
	RoleAdmin    = "admin"
)

var roleRanks = map[string]int{RoleNone: 0, RoleRead: 1, RoleTriage: 2, RoleWrite: 3, RoleMaintain: 4, RoleAdmin: 5}

// RoleAtLeast reports whether role is the minimum role or above it.
func RoleAtLeast(role, minimum string) bool {
	rank, known := roleRanks[role]
	wanted, valid := roleRanks[minimum]
	return known && valid && rank >= wanted
}

// RepositoryRole returns the current repository role of the exact actor:
// the built-in role GitHub reports as role_name (read, triage, write,
// maintain, or admin), or, for a custom role, the legacy permission it
// grants (read, write, or admin), so a custom role never counts as more
// than its base permission. An account that is no collaborator has
// RoleNone.
func (client *APIClient) RepositoryRole(ctx context.Context, credential, owner, repository, login string, actorID int64) (string, error) {
	if err := validateRepository(owner, repository); err != nil {
		return "", err
	}
	if actorID <= 0 || strings.TrimSpace(login) == "" || strings.ContainsAny(login, "/\\\x00") {
		return "", ErrInvalidAPIResponse
	}
	path := fmt.Sprintf("/repos/%s/%s/collaborators/%s/permission", url.PathEscape(owner), url.PathEscape(repository), url.PathEscape(login))
	var response struct {
		Permission string `json:"permission"`
		RoleName   string `json:"role_name"`
		User       struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		} `json:"user"`
	}
	if _, err := client.doJSONWithHeaders(ctx, http.MethodGet, path, credential, nil, &response); err != nil {
		var apiError *APIError
		if errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound {
			return RoleNone, nil
		}
		return "", err
	}
	if response.User.ID != actorID || !strings.EqualFold(response.User.Login, login) {
		return "", ErrInvalidAPIResponse
	}
	if _, builtin := roleRanks[response.RoleName]; builtin {
		return response.RoleName, nil
	}
	switch response.Permission {
	case RoleRead, RoleWrite, RoleAdmin, RoleNone:
		return response.Permission, nil
	}
	return RoleNone, nil
}

