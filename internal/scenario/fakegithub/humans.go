package fakegithub

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// AddOrganization adds an Organization account as a repository
// collaborator with permission. GitHub reports an Organization as the
// sender of the events it causes, with type Organization; it may label an
// Issue and comment as a human collaborator does, but it is never a User.
// An invalid or duplicate login is a programming error of the scenario and
// panics.
func (server *Server) AddOrganization(login string, permission Permission) User {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if !validName(login) || strings.HasSuffix(login, "[bot]") || server.accounts[login] != nil {
		panic(fmt.Sprintf("fakegithub: invalid or duplicate organization %q", login))
	}
	if !validPermission(permission) {
		panic(fmt.Sprintf("fakegithub: invalid permission %q", permission))
	}
	added := server.addAccount(login, "Organization", permission)
	return User{ID: added.id, Login: added.login}
}

// OpenPullRequest opens a Pull Request from the existing branch head into
// base as user, with title and body, as POST /repos/{owner}/{repo}/pulls
// does, and returns its number.
func (server *Server) OpenPullRequest(user User, head, base, title, body string) (int, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	author, err := server.human(user)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(title) == "" {
		return 0, errors.New("fakegithub: Pull Request title is required")
	}
	headSHA, headFound := server.branches[head]
	baseSHA, baseFound := server.branches[base]
	if !headFound || !baseFound || head == base {
		return 0, fmt.Errorf("fakegithub: head %q and base %q must be different existing branches", head, base)
	}
	for number := 1; number <= server.nextNumber; number++ {
		if found := server.items[number]; found != nil && found.pull != nil && found.state == "open" && found.pull.headRef == head && found.pull.baseRef == base {
			return 0, fmt.Errorf("fakegithub: a Pull Request already exists for %s:%s", server.owner, head)
		}
	}
	server.nextNumber++
	opened := &item{
		number: server.nextNumber, id: server.newID(itemIDs), title: title, body: body, state: "open", author: author, createdAt: server.now(),
		pull: &pullRequest{headRef: head, headSHA: headSHA, baseRef: base, baseSHA: baseSHA},
	}
	server.items[opened.number] = opened
	server.emit("pull_request", "opened", author, map[string]any{"number": opened.number, "pull_request": server.pullRequestPayload(opened)})
	server.logMutation(author, http.MethodPost, server.repositoryPath("/pulls"), map[string]string{"head": head, "base": base})
	return opened.number, nil
}

// ClosePullRequest closes the open Pull Request number as user, without
// merging it, as PATCH /repos/{owner}/{repo}/pulls/{number} with state
// closed does.
func (server *Server) ClosePullRequest(user User, number int) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull == nil {
		return fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	if target.state != "open" {
		return fmt.Errorf("fakegithub: Pull Request #%d is already %s", number, target.state)
	}
	server.setState(actor, target, "closed")
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/pulls/%d", number)), map[string]string{"state": "closed"})
	return nil
}
