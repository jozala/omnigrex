package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// roleServer serves the collaborator permission of maintainer (user ID 42)
// in owner/repo with status and body.
func roleServer(t *testing.T, status int, body string) *githubapi.APIClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/repos/owner/repo/collaborators/maintainer/permission" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(status)
		fmt.Fprint(response, body)
	}))
	t.Cleanup(server.Close)
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func permissionBody(permission, roleName string, userID int64, login string) string {
	return fmt.Sprintf(`{"permission":%q,"role_name":%q,"user":{"id":%d,"login":%q}}`, permission, roleName, userID, login)
}

// RepositoryRole is the actor policy's role (Q16, decision 10 of the V5
// tests): GitHub's role_name for a built-in role, which tells maintain from
// write and triage from read, though the legacy permission reports them as
// write and read.
func TestRepositoryRoleReportsTheBuiltInRoleName(t *testing.T) {
	for _, builtin := range []struct{ roleName, permission string }{
		{githubapi.RoleRead, "read"},
		{githubapi.RoleTriage, "read"},
		{githubapi.RoleWrite, "write"},
		{githubapi.RoleMaintain, "write"},
		{githubapi.RoleAdmin, "admin"},
	} {
		t.Run(builtin.roleName, func(t *testing.T) {
			client := roleServer(t, http.StatusOK, permissionBody(builtin.permission, builtin.roleName, 42, "maintainer"))
			role, err := client.RepositoryRole(context.Background(), "fixture-token", "owner", "repo", "maintainer", 42)
			if err != nil || role != builtin.roleName {
				t.Errorf("RepositoryRole() = %q, %v, want %q", role, err, builtin.roleName)
			}
		})
	}
}

// A custom role counts as the legacy permission it grants, never as more:
// GitHub reports its own name as role_name, and its base role's legacy
// permission.
func TestRepositoryRoleOfACustomRoleIsItsLegacyPermission(t *testing.T) {
	for _, custom := range []struct{ roleName, permission, want string }{
		{"release-manager", "write", githubapi.RoleWrite},
		{"security-auditor", "read", githubapi.RoleRead},
		{"org-owner-proxy", "admin", githubapi.RoleAdmin},
	} {
		t.Run(custom.roleName, func(t *testing.T) {
			client := roleServer(t, http.StatusOK, permissionBody(custom.permission, custom.roleName, 42, "maintainer"))
			role, err := client.RepositoryRole(context.Background(), "fixture-token", "owner", "repo", "maintainer", 42)
			if err != nil || role != custom.want {
				t.Fatalf("RepositoryRole() = %q, %v, want %q", role, err, custom.want)
			}
			if custom.permission != "admin" && integration.PermissionAtLeast(role, githubapi.RoleMaintain) {
				t.Errorf("custom role %s with permission %s reaches maintain, want never above its legacy permission", custom.roleName, custom.permission)
			}
		})
	}
}

// A legacy permission that is none of GitHub's documented values (admin,
// write, read, none) fails closed as RoleNone rather than as an error: the
// actor is below every actor policy, so the trigger is ignored, as it is for
// a non-collaborator, and a delivery is not retried for good.
func TestRepositoryRoleOfAnUnknownPermissionIsNone(t *testing.T) {
	for _, permission := range []string{"superuser", "maintain", ""} {
		t.Run(permission, func(t *testing.T) {
			client := roleServer(t, http.StatusOK, permissionBody(permission, "custom-role", 42, "maintainer"))
			role, err := client.RepositoryRole(context.Background(), "fixture-token", "owner", "repo", "maintainer", 42)
			if err != nil || role != githubapi.RoleNone {
				t.Errorf("RepositoryRole() = %q, %v, want %q", role, err, githubapi.RoleNone)
			}
		})
	}
}

// An account that is no collaborator, which GitHub answers with 404, has
// RoleNone; another failure of the read is an error, never a role.
func TestRepositoryRoleOfANonCollaboratorIsNone(t *testing.T) {
	client := roleServer(t, http.StatusNotFound, `{"message":"Not Found"}`)
	role, err := client.RepositoryRole(context.Background(), "fixture-token", "owner", "repo", "maintainer", 42)
	if err != nil || role != githubapi.RoleNone {
		t.Errorf("RepositoryRole() of a non-collaborator = %q, %v, want %q", role, err, githubapi.RoleNone)
	}
	client = roleServer(t, http.StatusForbidden, `{"message":"Resource not accessible by integration"}`)
	if role, err := client.RepositoryRole(context.Background(), "fixture-token", "owner", "repo", "maintainer", 42); err == nil {
		t.Errorf("RepositoryRole() of a forbidden read = %q, want an error", role)
	}
}

// The role is the exact actor's: a response for another user ID, or for
// another login, is an invalid response, never that user's role.
func TestRepositoryRoleRequiresTheExactActor(t *testing.T) {
	for name, body := range map[string]string{
		"another user ID": permissionBody("admin", githubapi.RoleAdmin, 99, "maintainer"),
		"another login":   permissionBody("admin", githubapi.RoleAdmin, 42, "someone-else"),
	} {
		t.Run(name, func(t *testing.T) {
			client := roleServer(t, http.StatusOK, body)
			role, err := client.RepositoryRole(context.Background(), "fixture-token", "owner", "repo", "maintainer", 42)
			if !errors.Is(err, githubapi.ErrInvalidAPIResponse) || role != "" {
				t.Errorf("RepositoryRole() = %q, %v, want %v", role, err, githubapi.ErrInvalidAPIResponse)
			}
		})
	}
}
