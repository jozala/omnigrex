package fakegithub

import (
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/workspace"
)

// PublicationFile is the file every publication writes. A scripted runtime
// has no workspace, so a publication commits one change: the file names the
// commit the publication builds on, which always changes the tree and keeps
// every SHA a function of the scenario alone.
const PublicationFile = ".scenario/publication"

// Publisher is the workspace publisher of every scenario target, bound
// behind the GitHub capability group's publish_changes. Like the production
// workspace lifecycle it checks the expected branch head, writes the
// proposed commit onto the publication base, accepts the proposed tip
// through the provider's port, and pushes the tip with a lease on the
// expected head, authenticated by the Turn's installation token, so the
// push and its webhooks are the App bot's.
type Publisher struct {
	server *Server
	base   gitremote.BaseURL
}

// NewPublisher returns the publisher of server's repository, and of those
// that AddRepository adds to it, at the default Git remote, the one the
// GitHub capability group publishes to.
func NewPublisher(server *Server) (*Publisher, error) {
	base, err := gitremote.ParseBaseURL("")
	if err != nil {
		return nil, fmt.Errorf("fakegithub: Git remote: %w", err)
	}
	return &Publisher{server: server, base: base}, nil
}

// repositoryAt is the Server of the repository at repositoryURL.
func (publisher *Publisher) repositoryAt(repositoryURL string) (*Server, error) {
	for _, candidate := range append([]*Server{publisher.server}, publisher.server.addedRepositories()...) {
		if at, err := publisher.base.RepositoryURL(candidate.owner, candidate.repository); err == nil && at == repositoryURL {
			return candidate, nil
		}
	}
	return nil, fmt.Errorf("fakegithub: no repository at %s", repositoryURL)
}

// Publish publishes one commit onto publication's branch. A branch head
// other than the expected one, the branch's absence when one is expected
// included, fails with *workspace.UnexpectedHeadError before a tip is
// proposed or a commit is stored.
func (publisher *Publisher) Publish(ctx context.Context, publication workspace.Publication) (workspace.PublicationResult, error) {
	server, err := publisher.repositoryAt(publication.RepositoryURL)
	if err != nil {
		return workspace.PublicationResult{}, err
	}
	if publication.RecordProposedTip == nil {
		return workspace.PublicationResult{}, errors.New("fakegithub: a publication needs its proposed tip port")
	}
	server.mutex.Lock()
	if err := server.expectHead(publication.Branch, publication.ExpectedOldHead); err != nil {
		server.mutex.Unlock()
		return workspace.PublicationResult{}, err
	}
	head, err := server.writeCommit(publication.BaseRevision, map[string]string{PublicationFile: publication.BaseRevision + "\n"})
	server.mutex.Unlock()
	if err != nil {
		return workspace.PublicationResult{}, fmt.Errorf("fakegithub: write publication commit: %w", err)
	}
	if err := publication.RecordProposedTip(ctx, head); err != nil {
		return workspace.PublicationResult{}, fmt.Errorf("record proposed publication tip: %w", err)
	}
	if err := server.pushCommit(publication.Credential, publication.Branch, publication.ExpectedOldHead, head); err != nil {
		return workspace.PublicationResult{}, err
	}
	return workspace.PublicationResult{Head: head, Changed: true}, nil
}

// expectHead fails with *workspace.UnexpectedHeadError unless branch is at
// expected, or absent when expected is empty. Callers hold the mutex.
func (server *Server) expectHead(branch, expected string) error {
	if actual := server.branches[branch]; actual != expected {
		return &workspace.UnexpectedHeadError{Branch: branch, Expected: expected, Actual: actual}
	}
	return nil
}

// pushCommit moves branch to the stored commit sha as the App bot that
// credential, an installation token, acts as: a git push over HTTPS with
// --force-with-lease=<branch>:<expected>. A push whose lease does not hold
// fails with *workspace.UnexpectedHeadError; any other refusal wraps
// workspace.ErrPushRejected. A failed push changes nothing.
func (server *Server) pushCommit(credential, branch, expected, sha string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	app := server.appOfToken(credential)
	switch {
	case app == nil:
		return fmt.Errorf("%w: authentication failed", workspace.ErrPushRejected)
	case !validBranch(branch) || branch == server.defaultBranch:
		return fmt.Errorf("%w: an App may not push to branch %q", workspace.ErrPushRejected, branch)
	case server.commits[sha] == nil || sha == expected:
		return fmt.Errorf("%w: commit %q is no new head", workspace.ErrPushRejected, sha)
	}
	if err := server.expectHead(branch, expected); err != nil {
		return err
	}
	if conflict := server.refConflict(branch); expected == "" && conflict != "" {
		return fmt.Errorf("%w: cannot lock ref 'refs/heads/%s': 'refs/heads/%s' exists", workspace.ErrPushRejected, branch, conflict)
	}
	server.advanceBranch(app.bot, branch, sha, "push")
	return nil
}

// ErrNotModeled is returned by the publication recovery operations the fake
// Git remote does not model, so a scenario that reaches them fails loudly
// instead of recovering against invented evidence.
var ErrNotModeled = errors.New("fakegithub: publication recovery is not modeled")

// ObserveRemoteBranch returns the head of branch at the remote, or "" when
// the branch does not exist, as git ls-remote authenticated by credential
// does.
func (publisher *Publisher) ObserveRemoteBranch(_ context.Context, repositoryURL, credential, branch string) (string, error) {
	server, err := publisher.repositoryAt(repositoryURL)
	if err != nil {
		return "", err
	}
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if server.appOfToken(credential) == nil {
		return "", errors.New("fakegithub: Git authentication failed")
	}
	return server.branches[branch], nil
}

// ReconcilePublication is not modeled: it fails with ErrNotModeled.
func (publisher *Publisher) ReconcilePublication(context.Context, workspace.PublicationReconciliation) (workspace.PublicationReconciliationResult, error) {
	return workspace.PublicationReconciliationResult{}, ErrNotModeled
}

// PrepareRecoveredPublication is not modeled: it fails with ErrNotModeled.
func (publisher *Publisher) PrepareRecoveredPublication(context.Context, string, string, string, string) error {
	return ErrNotModeled
}
