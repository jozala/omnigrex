package github

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrInvalidCommitMessage is a commit message that is empty or blank.
var ErrInvalidCommitMessage = errors.New("invalid Git commit message")

// ValidRepositoryPath reports whether value is a file path that the
// contents API reads and writes: relative, slash-separated, valid UTF-8,
// without empty, ".", or ".." segments, backslashes, or control
// characters.
func ValidRepositoryPath(value string) bool { return validRepositoryPath(value) }

// BlobSHA is the Git blob SHA of content, which the contents API reports
// for a file and expects back to replace it.
func BlobSHA(content []byte) string {
	digest := sha1.New()
	fmt.Fprintf(digest, "blob %d\x00", len(content))
	digest.Write(content)
	return hex.EncodeToString(digest.Sum(nil))
}

// CreateBranch creates branch at the commit sha. A branch that exists
// already is a 422 APIError, which BranchExists reports.
func (client *APIClient) CreateBranch(ctx context.Context, installationToken, owner, repository, branch, sha string) error {
	if err := validateRepository(owner, repository); err != nil {
		return err
	}
	if !validGitRefName(branch) {
		return &ConfigurationError{Cause: ErrInvalidBranch}
	}
	if !validCommitSHA(sha) {
		return &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}
	payload := struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	}{Ref: "refs/heads/" + branch, SHA: sha}
	var created struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	path := fmt.Sprintf("/repos/%s/%s/git/refs", url.PathEscape(owner), url.PathEscape(repository))
	if err := client.doJSON(ctx, http.MethodPost, path, installationToken, payload, &created); err != nil {
		return err
	}
	if created.Ref != payload.Ref || created.Object.SHA != sha {
		return fmt.Errorf("%w: created branch response does not match request", ErrInvalidAPIResponse)
	}
	return nil
}

// BranchExists reports the error of a branch creation that found the
// branch already there.
func BranchExists(err error) bool {
	var apiError *APIError
	return errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnprocessableEntity &&
		strings.EqualFold(strings.TrimSpace(apiError.Message), "Reference already exists")
}

// WriteFileRequest is one file that WriteRepositoryFile commits: Content at
// Path, onto Branch, with Message. BlobSHA is the blob of the file it
// replaces (BlobSHA), "" for a new file.
type WriteFileRequest struct {
	Path, Branch, Message string
	Content               []byte
	BlobSHA               string
}

// WrittenFile is the commit that WriteRepositoryFile created and its
// parent, the head of the branch it was written onto.
type WrittenFile struct {
	Commit, Parent string
}

// WriteRepositoryFile commits one file onto a branch through the contents
// API, as a new commit on the branch's head that GitHub pushes as a
// fast-forward, never rewriting the branch. GitHub refuses a BlobSHA that
// is no longer the file's with a 409 APIError, and a write that a branch
// policy refuses with a 409 or a 422 APIError.
func (client *APIClient) WriteRepositoryFile(ctx context.Context, installationToken, owner, repository string, input WriteFileRequest) (WrittenFile, error) {
	if err := validateRepository(owner, repository); err != nil {
		return WrittenFile{}, err
	}
	if !validRepositoryPath(input.Path) {
		return WrittenFile{}, &ConfigurationError{Cause: ErrInvalidRepositoryPath}
	}
	if !validGitRefName(input.Branch) {
		return WrittenFile{}, &ConfigurationError{Cause: ErrInvalidBranch}
	}
	if strings.TrimSpace(input.Message) == "" {
		return WrittenFile{}, &ConfigurationError{Cause: ErrInvalidCommitMessage}
	}
	if input.BlobSHA != "" && !validCommitSHA(input.BlobSHA) {
		return WrittenFile{}, &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}
	payload := struct {
		Message string `json:"message"`
		Content string `json:"content"`
		Branch  string `json:"branch"`
		SHA     string `json:"sha,omitempty"`
	}{Message: input.Message, Content: base64.StdEncoding.EncodeToString(input.Content), Branch: input.Branch, SHA: input.BlobSHA}
	var written struct {
		Content struct {
			Path string `json:"path"`
			SHA  string `json:"sha"`
		} `json:"content"`
		Commit struct {
			SHA     string `json:"sha"`
			Parents []struct {
				SHA string `json:"sha"`
			} `json:"parents"`
		} `json:"commit"`
	}
	path := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repository) + "/contents/" + escapeRepositoryPath(input.Path)
	if err := client.doJSON(ctx, http.MethodPut, path, installationToken, payload, &written); err != nil {
		return WrittenFile{}, err
	}
	if written.Content.Path != input.Path || written.Content.SHA != BlobSHA(input.Content) || !validCommitSHA(written.Commit.SHA) ||
		len(written.Commit.Parents) != 1 || !validCommitSHA(written.Commit.Parents[0].SHA) {
		return WrittenFile{}, fmt.Errorf("%w: written file response is incomplete or does not match request", ErrInvalidAPIResponse)
	}
	return WrittenFile{Commit: written.Commit.SHA, Parent: written.Commit.Parents[0].SHA}, nil
}

// CommitChange is one file that a commit changes from its parent: its
// path, how it changed, and, for a rename or a copy, the path it came from.
type CommitChange struct {
	Filename         string                `json:"filename"`
	Status           PullRequestFileStatus `json:"status"`
	PreviousFilename string                `json:"previous_filename,omitempty"`
}

// Commit is a commit with its message, its parents, and the files it
// changes from its first parent.
type Commit struct {
	SHA     string
	Message string
	Parents []string
	Files   []CommitChange
}

// GetCommit reads the commit sha with its message, its parents, and the
// files it changes. GitHub lists at most 300 changed files of a commit; a caller
// that needs no more, such as one that accepts a commit of one file, needs
// no further page.
func (client *APIClient) GetCommit(ctx context.Context, installationToken, owner, repository, sha string) (Commit, error) {
	if err := validateRepository(owner, repository); err != nil {
		return Commit{}, err
	}
	if !validCommitSHA(sha) {
		return Commit{}, &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}
	var read struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
		Files []CommitChange `json:"files"`
	}
	path := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repository) + "/commits/" + sha
	if err := client.doJSON(ctx, http.MethodGet, path, installationToken, nil, &read); err != nil {
		return Commit{}, err
	}
	invalid := fmt.Errorf("%w: commit response is incomplete or does not match request", ErrInvalidAPIResponse)
	if read.SHA != sha {
		return Commit{}, invalid
	}
	commit := Commit{SHA: read.SHA, Message: read.Commit.Message, Files: read.Files}
	for _, parent := range read.Parents {
		if !validCommitSHA(parent.SHA) {
			return Commit{}, invalid
		}
		commit.Parents = append(commit.Parents, parent.SHA)
	}
	for _, file := range read.Files {
		renamed := file.Status == PullRequestFileRenamed || file.Status == PullRequestFileCopied
		if !validRepositoryPath(file.Filename) || !validPullRequestFileStatus(file.Status) ||
			renamed != (file.PreviousFilename != "") || renamed && !validRepositoryPath(file.PreviousFilename) {
			return Commit{}, invalid
		}
	}
	return commit, nil
}
