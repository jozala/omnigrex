package github

import (
	"context"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// ContentReader is the part of GitHub that reads a repository's content.
type ContentReader interface {
	ResolveDefaultBranchCommit(ctx context.Context, credential, owner, repository string) (string, error)
	ListRepositoryDirectoryFiles(ctx context.Context, credential, owner, repository, directory, commitSHA string) ([]string, error)
	FetchRepositoryFile(ctx context.Context, credential, owner, repository, path, commitSHA string) ([]byte, error)
}

// RepositoryContent is the content of the repository owner/name read
// through github with credential, as the Definition and Agent Profile
// loaders read it (definition.Content), such as for omnigrex doctor: a
// directory that the commit does not hold is an empty listing, as for the
// coordinator (Reads).
func RepositoryContent(github ContentReader, credential, owner, name string) definition.Content {
	return repositoryContent{github: github, credential: credential, owner: owner, name: name}
}

type repositoryContent struct {
	github                  ContentReader
	credential, owner, name string
}

func (content repositoryContent) DefaultBranchCommit(ctx context.Context) (string, error) {
	return content.github.ResolveDefaultBranchCommit(ctx, content.credential, content.owner, content.name)
}

func (content repositoryContent) ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error) {
	files, err := content.github.ListRepositoryDirectoryFiles(ctx, content.credential, content.owner, content.name, directory, commitSHA)
	if NotFound(err) {
		return nil, nil
	}
	return files, err
}

func (content repositoryContent) FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error) {
	return content.github.FetchRepositoryFile(ctx, content.credential, content.owner, content.name, path, commitSHA)
}
