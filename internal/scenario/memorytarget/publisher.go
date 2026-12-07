package memorytarget

import (
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/workspace"
)

// publicationFile is the file every publication writes. The scripted runtime
// has no workspace, so a publication commits one change: the file names the
// commit the publication builds on, which always changes the tree and keeps
// every SHA a function of the scenario alone.
const publicationFile = ".scenario/publication"

// botPublisher is the workspace publisher behind publish_changes. Like the
// production workspace lifecycle it writes the proposed commit onto the
// publication base, accepts the proposed tip through the provider's port,
// and then pushes it with a lease on the expected branch head, authenticated
// by the Turn's installation token, so the push is the App bot's.
type botPublisher struct {
	github        *fakegithub.Server
	repositoryURL string
}

func newBotPublisher(github *fakegithub.Server) (botPublisher, error) {
	base, err := gitremote.ParseBaseURL("")
	if err != nil {
		return botPublisher{}, fmt.Errorf("memorytarget: Git remote: %w", err)
	}
	repositoryURL, err := base.RepositoryURL(scenario.Owner, scenario.Repository)
	if err != nil {
		return botPublisher{}, fmt.Errorf("memorytarget: Git remote: %w", err)
	}
	return botPublisher{github: github, repositoryURL: repositoryURL}, nil
}

func (publisher botPublisher) Publish(ctx context.Context, publication workspace.Publication) (workspace.PublicationResult, error) {
	if publication.RepositoryURL != publisher.repositoryURL {
		return workspace.PublicationResult{}, fmt.Errorf("memorytarget: no repository at %s", publication.RepositoryURL)
	}
	if publication.RecordProposedTip == nil {
		return workspace.PublicationResult{}, errors.New("memorytarget: a publication needs its proposed tip port")
	}
	head, err := publisher.github.WriteCommit(publication.BaseRevision, map[string]string{publicationFile: publication.BaseRevision + "\n"})
	if err != nil {
		return workspace.PublicationResult{}, fmt.Errorf("memorytarget: write publication commit: %w", err)
	}
	if err := publication.RecordProposedTip(ctx, head); err != nil {
		return workspace.PublicationResult{}, fmt.Errorf("record proposed publication tip: %w", err)
	}
	err = publisher.github.PushCommit(publication.Credential, publication.Branch, publication.ExpectedOldHead, head)
	var mismatch *fakegithub.HeadMismatchError
	if errors.As(err, &mismatch) {
		return workspace.PublicationResult{}, &workspace.UnexpectedHeadError{Expected: mismatch.Expected, Actual: mismatch.Actual, Branch: mismatch.Branch}
	}
	if err != nil {
		return workspace.PublicationResult{}, fmt.Errorf("%w: %v", workspace.ErrPushRejected, err)
	}
	return workspace.PublicationResult{Head: head, Changed: true}, nil
}
