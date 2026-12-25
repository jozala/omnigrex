package fakegithub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// AddRepository adds another repository of the same owner to the
// installations of the Apps, as an owner grants an installed App a further
// repository, and returns its Server. The initial default-branch commit
// holds files, and the human collaborators added so far are its
// collaborators as well.
//
// The API at the first Server's URL serves both repositories, an
// installation token acts on either, and ProcessNext of the first Server
// also posts the webhooks of the added one. Humans act on the added
// repository through the returned Server, which has its own Issues,
// branches, projection, and mutation log. Only the first Server adds
// repositories, and closing it closes them.
func (server *Server) AddRepository(name string, id int64, files map[string]string) (*Server, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if server.first != nil {
		return nil, fmt.Errorf("fakegithub: %s was added itself; add %s to the first repository", server.repository, name)
	}
	for _, existing := range append([]*Server{server}, server.added...) {
		if existing.repository == name || existing.repositoryID == id {
			return nil, fmt.Errorf("fakegithub: duplicate repository %s with ID %d", name, id)
		}
	}
	apps := make([]App, 0, len(server.installations))
	for _, installed := range server.installations {
		apps = append(apps, installed.app)
	}
	added, err := New(Config{
		Owner: server.owner, Repository: name, RepositoryID: id, DefaultBranch: server.defaultBranch,
		Files: files, Apps: apps, WebhookSecret: server.secret, Now: server.now,
	})
	if err != nil {
		return nil, err
	}
	for login, existing := range server.accounts {
		if existing.kind == "User" {
			collaborator := *existing
			added.accounts[login] = &collaborator
		}
	}
	added.first, added.receiver, added.commentNow = server, server.receiver, server.commentNow
	server.added = append(server.added, added)
	added.ordinal = len(server.added)
	return added, nil
}

// HasRepository reports whether the Apps are installed on owner's
// repository name: this repository or an added one.
func (server *Server) HasRepository(owner, name string) bool {
	return slices.ContainsFunc(append([]*Server{server}, server.addedRepositories()...), func(candidate *Server) bool {
		return candidate.owner == owner && candidate.repository == name && !candidate.uninstalled.Load()
	})
}

// addedRepositories are the Servers that AddRepository added. The caller
// must not hold the mutex.
func (server *Server) addedRepositories() []*Server {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	return slices.Clone(server.added)
}

// serveAll answers one REST call on the repository that its path names, by
// name or by ID, and on the first one otherwise.
func (server *Server) serveAll(response http.ResponseWriter, raw *http.Request) {
	for _, added := range server.addedRepositories() {
		named := fmt.Sprintf("/repos/%s/%s", added.owner, added.repository)
		numbered := fmt.Sprintf("/repositories/%d", added.repositoryID)
		if path := raw.URL.Path + "/"; strings.HasPrefix(path, named+"/") || strings.HasPrefix(path, numbered+"/") {
			added.serveAPI(response, raw)
			return
		}
	}
	server.serveAPI(response, raw)
}

// installationOf is this repository's installation of the App that the
// first Server's installation token credential acts as, or nil. Callers
// hold this Server's mutex, never the first one's.
func (server *Server) installationOf(credential string) *installation {
	server.first.mutex.Lock()
	minted := server.first.appOfToken(credential)
	server.first.mutex.Unlock()
	if minted == nil {
		return nil
	}
	index := slices.IndexFunc(server.installations, func(installed *installation) bool { return installed.app.Slug == minted.app.Slug })
	return server.installations[index]
}

// sharedID allocates the next identity of kind from the first Server, so
// that no object of an added repository shares one with another
// repository's. Callers hold this Server's mutex, never the first one's.
func (server *Server) sharedID(kind sequence) int64 {
	server.first.mutex.Lock()
	defer server.first.mutex.Unlock()
	return server.first.newID(kind)
}
