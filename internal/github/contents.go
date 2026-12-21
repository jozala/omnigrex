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
// contents API reads and a tree holds: relative, slash-separated, valid UTF-8,
// without empty, ".", or ".." segments, backslashes, or control
// characters.
func ValidRepositoryPath(value string) bool { return validRepositoryPath(value) }

// BlobSHA is the Git blob SHA of content, which GitHub reports for a file
// and returns for a blob it created (CreateFileCommit checks it).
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

// CommitFileRequest is one file that CreateFileCommit commits: Content at
// Path, on the commit Parent, with Message.
type CommitFileRequest struct {
	Parent, Path, Message string
	Content               []byte
}

// CreateFileCommit creates a commit on input.Parent whose tree is the
// parent's with input.Content at input.Path, with input.Message, through
// the git data API, and returns its SHA. It reads the parent's tree and
// creates the blob, a tree on the parent's tree, and the commit, and moves
// no branch: the commit stays unreachable until a branch is created at it
// or updated to it (CreateBranch, UpdateBranch), so a caller can record it
// first. A call that fails leaves at most objects that no branch reaches.
func (client *APIClient) CreateFileCommit(ctx context.Context, installationToken, owner, repository string, input CommitFileRequest) (string, error) {
	if err := validateRepository(owner, repository); err != nil {
		return "", err
	}
	if !validCommitSHA(input.Parent) {
		return "", &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}
	if !validRepositoryPath(input.Path) {
		return "", &ConfigurationError{Cause: ErrInvalidRepositoryPath}
	}
	if strings.TrimSpace(input.Message) == "" {
		return "", &ConfigurationError{Cause: ErrInvalidCommitMessage}
	}
	git := fmt.Sprintf("/repos/%s/%s/git", url.PathEscape(owner), url.PathEscape(repository))
	invalid := func(what string) error {
		return fmt.Errorf("%w: %s response is incomplete or does not match request", ErrInvalidAPIResponse, what)
	}
	type object struct {
		SHA string `json:"sha"`
	}
	var parent struct {
		SHA  string `json:"sha"`
		Tree object `json:"tree"`
	}
	if err := client.doJSON(ctx, http.MethodGet, git+"/commits/"+input.Parent, installationToken, nil, &parent); err != nil {
		return "", err
	}
	if parent.SHA != input.Parent || !validCommitSHA(parent.Tree.SHA) {
		return "", invalid("parent commit")
	}
	var blob object
	if err := client.doJSON(ctx, http.MethodPost, git+"/blobs", installationToken, map[string]string{
		"content": base64.StdEncoding.EncodeToString(input.Content), "encoding": "base64",
	}, &blob); err != nil {
		return "", err
	}
	if blob.SHA != BlobSHA(input.Content) {
		return "", invalid("blob")
	}
	var tree object
	if err := client.doJSON(ctx, http.MethodPost, git+"/trees", installationToken, map[string]any{
		"base_tree": parent.Tree.SHA,
		"tree":      []map[string]string{{"path": input.Path, "mode": "100644", "type": "blob", "sha": blob.SHA}},
	}, &tree); err != nil {
		return "", err
	}
	if !validCommitSHA(tree.SHA) {
		return "", invalid("tree")
	}
	var commit struct {
		SHA     string   `json:"sha"`
		Tree    object   `json:"tree"`
		Parents []object `json:"parents"`
	}
	if err := client.doJSON(ctx, http.MethodPost, git+"/commits", installationToken, map[string]any{
		"message": input.Message, "tree": tree.SHA, "parents": []string{input.Parent},
	}, &commit); err != nil {
		return "", err
	}
	if !validCommitSHA(commit.SHA) || commit.Tree.SHA != tree.SHA || len(commit.Parents) != 1 || commit.Parents[0].SHA != input.Parent {
		return "", invalid("commit")
	}
	return commit.SHA, nil
}

// UpdateBranch moves branch to the commit sha without force, so GitHub
// moves it only as a fast-forward: a sha that does not contain the
// branch's head is a 422 APIError, which NotFastForward reports, and a
// branch policy's refusal, such as a ruleset's, is a 409, 422, or 403
// APIError.
func (client *APIClient) UpdateBranch(ctx context.Context, installationToken, owner, repository, branch, sha string) error {
	if err := validateRepository(owner, repository); err != nil {
		return err
	}
	if !validGitRefName(branch) {
		return &ConfigurationError{Cause: ErrInvalidBranch}
	}
	if !validCommitSHA(sha) {
		return &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}
	var updated struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	path := fmt.Sprintf("/repos/%s/%s/git/refs/heads/%s", url.PathEscape(owner), url.PathEscape(repository), escapeRef(branch))
	if err := client.doJSON(ctx, http.MethodPatch, path, installationToken, map[string]any{"sha": sha, "force": false}, &updated); err != nil {
		return err
	}
	if updated.Ref != "refs/heads/"+branch || updated.Object.SHA != sha {
		return fmt.Errorf("%w: updated branch response does not match request", ErrInvalidAPIResponse)
	}
	return nil
}

// NotFastForward reports the error of a branch update whose commit does
// not contain the branch's head, since the branch moved.
func NotFastForward(err error) bool {
	var apiError *APIError
	return errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnprocessableEntity &&
		strings.EqualFold(strings.TrimSpace(apiError.Message), "Update is not a fast forward")
}
