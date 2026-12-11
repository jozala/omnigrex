// Package identity holds the GitHub provider's identities that the GitHub
// webhook intake shares with the provider: the provider's name and the
// collaboration channel of an Issue. It imports neither, so both use it.
package identity

import (
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Name is the GitHub provider's name.
const Name = "github"

// IssueChannel is the collaboration channel of an Issue: its repository and
// Issue identities, which never change while the Issue exists. The Issue
// number is no part of it, since the identities alone name the Issue. A
// repository or Issue identity that is not positive names no Issue.
func IssueChannel(repositoryID, issueID int64) (repository.CollaborationChannel, error) {
	if repositoryID <= 0 || issueID <= 0 {
		return repository.CollaborationChannel{}, fmt.Errorf("repository %d and Issue %d name no GitHub Issue: %w", repositoryID, issueID, repository.ErrInvalid)
	}
	return repository.CollaborationChannel{Provider: Name, ID: fmt.Sprintf("repositories/%d/issues/%d", repositoryID, issueID)}, nil
}
