package fakegithub

import (
	"fmt"
	"net/http"
	"slices"
	"time"
)

// SetRepositoryInstalled adds this repository to the installations of the Apps,
// or takes it out of them, as an owner does in the settings of the
// installation, and emits installation_repositories. The API serves no App a
// repository that is not in the installations. A repository that AddRepository
// added is in them without a webhook, as when its delivery was lost.
func (server *Server) SetRepositoryInstalled(installed bool) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.uninstalled.Store(!installed)
	action, added, removed := "added", []any{server.installedPayload()}, []any{}
	if !installed {
		action, added, removed = "removed", removed, added
	}
	server.deliver("installation_repositories", action, map[string]any{
		"installation": server.installationPayload(server.installations[0]), "repository_selection": "selected",
		"repositories_added": added, "repositories_removed": removed, "requester": nil, "sender": server.ownerPayload(),
	})
}

// RenameRepository gives this repository another name of the same owner, while nothing
// calls the API. GitHub tells that only to who subscribed to the event of the
// repository, which the Apps did not.
func (server *Server) RenameRepository(name string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.repository = name
}

// InstallationChange is what an owner does with the installations of the Apps.
type InstallationChange string

const (
	InstallationDeleted     InstallationChange = "deleted"
	InstallationCreated     InstallationChange = "created"
	InstallationSuspended   InstallationChange = "suspend"
	InstallationUnsuspended InstallationChange = "unsuspend"
)

// ChangeInstallation changes the installations of all Apps and emits the
// installation webhook with the repositories in them. While they are deleted or
// suspended, no App reaches any repository, and its earlier tokens are gone.
// Only the first Server changes them.
func (server *Server) ChangeInstallation(change InstallationChange) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if server.first != nil {
		panic("fakegithub: the installations are those of the first repository")
	}
	server.installationState = change
	if !server.serving() {
		clear(server.tokens)
	}
	repositories := []any{}
	for _, repository := range server.installedRepositories(nil) {
		repositories = append(repositories, repository.installedPayload())
	}
	server.deliver("installation", string(change), map[string]any{
		"installation": server.installationPayload(server.installations[0]), "repositories": repositories,
		"requester": nil, "sender": server.ownerPayload(),
	})
}

// LoseDeliveries drops the webhooks that ProcessNext did not post yet, as when
// the receiver was down: GitHub does not post them again.
func (server *Server) LoseDeliveries() {
	for _, repository := range append([]*Server{server}, server.addedRepositories()...) {
		repository.mutex.Lock()
		repository.delivered = len(repository.deliveries)
		repository.mutex.Unlock()
	}
}

// serving reports whether the installations are neither deleted nor suspended.
// Callers hold the mutex of the first Server.
func (server *Server) serving() bool {
	return server.installationState != InstallationDeleted && server.installationState != InstallationSuspended
}

// inInstallations reports whether the Apps reach this repository. Callers hold
// this Server's mutex, and never the first one's.
func (server *Server) inInstallations() bool {
	if server.uninstalled.Load() {
		return false
	}
	if server.first == nil {
		return server.serving()
	}
	server.first.mutex.Lock()
	defer server.first.mutex.Unlock()
	return server.first.serving()
}

// installedRepositories are the repositories in the installations, limited to
// those with the IDs limit unless it is empty. Callers hold the mutex of the
// first Server.
func (server *Server) installedRepositories(limit []int64) []*Server {
	return slices.DeleteFunc(append([]*Server{server}, server.added...), func(repository *Server) bool {
		return repository.uninstalled.Load() || len(limit) != 0 && !slices.Contains(limit, repository.repositoryID)
	})
}

// listInstallations answers GET /app/installations.
func (server *Server) listInstallations(call request) (int, any, *apiError) {
	if server.installationState == InstallationDeleted {
		return ok([]any{})
	}
	return ok([]any{server.installationPayload(call.app)})
}

// listInstallationRepositories answers GET /installation/repositories, in pages
// with a Link header to the next one.
func (server *Server) listInstallationRepositories(call *request, credential string) (int, any, *apiError) {
	perPage, page, answer := pageOf(call.query)
	if answer != nil {
		return 0, nil, answer
	}
	installed := server.installedRepositories(server.tokens[credential].repositories)
	first := min((page-1)*perPage, len(installed))
	last := min(first+perPage, len(installed))
	repositories := []any{}
	for _, repository := range installed[first:last] {
		repositories = append(repositories, repository.repositoryPayload())
	}
	if last < len(installed) {
		call.link = server.nextPage("/installation/repositories", call.query, page)
	}
	return ok(map[string]any{"total_count": len(installed), "repository_selection": "selected", "repositories": repositories})
}

func (server *Server) installationPayload(installed *installation) map[string]any {
	var suspended any
	if server.installationState == InstallationSuspended {
		suspended = server.now().Format(time.RFC3339)
	}
	return map[string]any{
		"id": installed.app.InstallationID, "app_id": installed.app.ID, "app_slug": installed.app.Slug,
		"account": map[string]any{"login": server.owner, "id": 1, "type": "Organization"}, "target_type": "Organization",
		"repository_selection": "selected", "suspended_at": suspended,
	}
}

// installedPayload is how installation webhooks name a repository.
func (server *Server) installedPayload() map[string]any {
	return map[string]any{
		"id": server.repositoryID, "node_id": fmt.Sprintf("R_%d", server.repositoryID), "name": server.repository,
		"full_name": server.owner + "/" + server.repository, "private": true,
	}
}

// ownerPayload is the account that changes the installations.
func (server *Server) ownerPayload() map[string]any {
	return map[string]any{"id": 1, "login": server.owner + "-owner", "type": "User"}
}

// installationMissing is the answer to an App that asks for a token of an
// installation that is deleted or suspended, or nil.
func (server *Server) installationMissing() *apiError {
	switch server.installationState {
	case InstallationDeleted:
		return failure(http.StatusNotFound, "Not Found")
	case InstallationSuspended:
		return failure(http.StatusForbidden, "This installation has been suspended")
	}
	return nil
}
