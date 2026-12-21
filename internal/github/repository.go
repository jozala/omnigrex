package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxRepositoryFileSize = 256 << 10
	// A response at this limit may have been truncated by the Contents API.
	MaxRepositoryDirectoryEntries = 1000
)

var (
	ErrInvalidCommitSHA      = errors.New("invalid Git commit SHA")
	ErrInvalidRepositoryPath = errors.New("invalid repository file path")
	ErrInvalidBranch         = errors.New("invalid Git branch name")
	ErrBranchRenamed         = errors.New("the Git branch was renamed")
)

// DefaultBranch identifies the repository's current default branch and
// exact head commit, with the committer date of that commit, or zero when
// GitHub reported none that parses as RFC 3339.
type DefaultBranch struct {
	Name        string
	CommitSHA   string
	CommittedAt time.Time
}

func (client *APIClient) ResolveDefaultBranchCommit(ctx context.Context, installationToken, owner, repository string) (string, error) {
	branch, err := client.ResolveDefaultBranch(ctx, installationToken, owner, repository)
	return branch.CommitSHA, err
}

func (client *APIClient) ResolveDefaultBranch(ctx context.Context, installationToken, owner, repository string) (DefaultBranch, error) {
	if err := validateRepository(owner, repository); err != nil {
		return DefaultBranch{}, err
	}
	var metadata struct {
		DefaultBranch string `json:"default_branch"`
	}
	repositoryPath := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repository)
	if err := client.doJSON(ctx, http.MethodGet, repositoryPath, installationToken, nil, &metadata); err != nil {
		return DefaultBranch{}, err
	}
	if !validGitRefName(metadata.DefaultBranch) {
		return DefaultBranch{}, fmt.Errorf("%w: repository default branch is invalid", ErrInvalidAPIResponse)
	}

	var commit struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date json.RawMessage `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	commitPath := repositoryPath + "/commits/" + url.PathEscape(metadata.DefaultBranch)
	if err := client.doJSON(ctx, http.MethodGet, commitPath, installationToken, nil, &commit); err != nil {
		return DefaultBranch{}, err
	}
	if !validCommitSHA(commit.SHA) {
		return DefaultBranch{}, fmt.Errorf("%w: default branch commit SHA is invalid", ErrInvalidAPIResponse)
	}
	return DefaultBranch{Name: metadata.DefaultBranch, CommitSHA: commit.SHA, CommittedAt: committerDate(commit.Commit.Committer.Date)}, nil
}

// committerDate parses the committer date of a commit leniently: a date
// that is missing, not a string, or not RFC 3339 is zero, which its callers
// treat as unknown, so it fails none of them.
func committerDate(raw json.RawMessage) time.Time {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return time.Time{}
	}
	date, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}
	}
	return date
}

// ResolveBranchHead returns the commit SHA at the head of branch. A branch
// that does not exist is an APIError with status 404, and one that was
// renamed is ErrBranchRenamed: GitHub redirects a renamed branch to its new
// name, the client follows the redirect, and the response names the new
// branch.
func (client *APIClient) ResolveBranchHead(ctx context.Context, installationToken, owner, repository, branch string) (string, error) {
	if err := validateRepository(owner, repository); err != nil {
		return "", err
	}
	if !validGitRefName(branch) {
		return "", &ConfigurationError{Cause: ErrInvalidBranch}
	}
	var observed struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	path := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repository) + "/branches/" + url.PathEscape(branch)
	if err := client.doJSON(ctx, http.MethodGet, path, installationToken, nil, &observed); err != nil {
		return "", err
	}
	if observed.Name != branch && validGitRefName(observed.Name) {
		return "", fmt.Errorf("%w: %s is now %s", ErrBranchRenamed, branch, observed.Name)
	}
	if observed.Name != branch || !validCommitSHA(observed.Commit.SHA) {
		return "", fmt.Errorf("%w: branch head is invalid", ErrInvalidAPIResponse)
	}
	return observed.Commit.SHA, nil
}

// BranchActivity is one change of a branch that GitHub's repository
// activity records, such as a push, a force push, or a Pull Request merge:
// at Timestamp, which has whole seconds, the branch moved from the commit
// Before to the commit After. Before is all zeros for a change that created
// the branch, and After for one that deleted it.
type BranchActivity struct {
	ID           int64     `json:"id"`
	NodeID       string    `json:"node_id"`
	Before       string    `json:"before"`
	After        string    `json:"after"`
	Ref          string    `json:"ref"`
	Timestamp    time.Time `json:"timestamp"`
	ActivityType string    `json:"activity_type"`
}

// maxActivityPages bounds the pages of one read of a branch's activity.
const maxActivityPages = 100

// ListBranchActivity reads the activity of branch newest first, across
// pages, up to and including its newest change at or before since: every
// change of the branch after since, and the one that left its head at
// since, or all of its recorded changes when none is that old. GitHub links
// the pages by the repository's ID, which must be repositoryID. It needs the
// Contents read permission.
func (client *APIClient) ListBranchActivity(ctx context.Context, installationToken, owner, repository string, repositoryID int64, branch string, since time.Time) ([]BranchActivity, error) {
	if err := validateRepository(owner, repository); err != nil {
		return nil, err
	}
	if repositoryID <= 0 {
		return nil, &ConfigurationError{Cause: ErrInvalidRepositoryID}
	}
	if !validGitRefName(branch) {
		return nil, &ConfigurationError{Cause: ErrInvalidBranch}
	}
	ref := "refs/heads/" + branch
	// GitHub lists the activity newest first by default.
	query := url.Values{"ref": []string{ref}, "per_page": []string{"100"}}
	repositoryPath := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repository) + "/activity"
	path := repositoryPath + "?" + query.Encode()
	activities := make([]BranchActivity, 0)
	seenPages, seenActivities := map[string]bool{}, map[int64]bool{}
	for path != "" {
		if seenPages[path] || len(seenPages) >= maxActivityPages {
			return nil, fmt.Errorf("%w: repeated or endless activity pagination", ErrInvalidAPIResponse)
		}
		seenPages[path] = true
		var page []BranchActivity
		header, err := client.doJSONWithHeaders(ctx, http.MethodGet, path, installationToken, nil, &page)
		if err != nil {
			return nil, err
		}
		if page == nil {
			return nil, fmt.Errorf("%w: activity response is not a list", ErrInvalidAPIResponse)
		}
		for _, activity := range page {
			if activity.ID <= 0 || activity.NodeID == "" || activity.Ref != ref || !validCommitSHA(activity.Before) || !validCommitSHA(activity.After) ||
				activity.Timestamp.IsZero() || !validActivityType(activity.ActivityType) {
				return nil, fmt.Errorf("%w: activity response is incomplete or names another branch", ErrInvalidAPIResponse)
			}
			if seenActivities[activity.ID] {
				return nil, fmt.Errorf("%w: duplicate activity id", ErrInvalidAPIResponse)
			}
			seenActivities[activity.ID] = true
			if last := len(activities) - 1; last >= 0 && activity.Timestamp.After(activities[last].Timestamp) {
				return nil, fmt.Errorf("%w: activity response is not newest first", ErrInvalidAPIResponse)
			}
			activities = append(activities, activity)
			if !activity.Timestamp.After(since) {
				return activities, nil
			}
		}
		next := nextLink(header.Get("Link"))
		if next == "" {
			break
		}
		if path, err = client.activityPaginationPath(repositoryPath, repositoryID, query, next); err != nil {
			return nil, err
		}
	}
	return activities, nil
}

// activityPaginationPath is the path of the next page of an activity read
// whose first page was repositoryPath with query: GitHub links it by the
// name or the ID of the same repository, with only its cursor changed.
func (client *APIClient) activityPaginationPath(repositoryPath string, repositoryID int64, query url.Values, next string) (string, error) {
	path, err := client.paginationPath(next)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(path)
	byID := fmt.Sprintf("/repositories/%d/activity", repositoryID)
	if err != nil || !strings.EqualFold(parsed.EscapedPath(), repositoryPath) && parsed.EscapedPath() != byID {
		return "", fmt.Errorf("%w: activity pagination identity mismatch", ErrInvalidAPIResponse)
	}
	continued := parsed.Query()
	continued.Del("after")
	continued.Del("before")
	if continued.Encode() != query.Encode() {
		return "", fmt.Errorf("%w: activity pagination query mismatch", ErrInvalidAPIResponse)
	}
	return path, nil
}

// validActivityType reports an activity type of GitHub's repository
// activity.
func validActivityType(value string) bool {
	switch value {
	case "push", "force_push", "branch_creation", "branch_deletion", "pr_merge", "merge_queue_merge":
		return true
	}
	return false
}

// ListRepositoryDirectoryFiles returns regular files that are direct children of directoryPath.
func (client *APIClient) ListRepositoryDirectoryFiles(ctx context.Context, installationToken, owner, repository, directoryPath, commitSHA string) ([]string, error) {
	if err := validateRepository(owner, repository); err != nil {
		return nil, err
	}
	if !validRepositoryPath(directoryPath) {
		return nil, &ConfigurationError{Cause: ErrInvalidRepositoryPath}
	}
	if !validCommitSHA(commitSHA) {
		return nil, &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}

	var entries []struct {
		Type            string  `json:"type"`
		Path            string  `json:"path"`
		Target          *string `json:"target"`
		SubmoduleGitURL *string `json:"submodule_git_url"`
	}
	requestPath := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repository) + "/contents/" + escapeRepositoryPath(directoryPath)
	requestPath += "?" + url.Values{"ref": []string{commitSHA}}.Encode()
	if err := client.doJSON(ctx, http.MethodGet, requestPath, installationToken, nil, &entries); err != nil {
		return nil, err
	}
	if entries == nil || len(entries) >= MaxRepositoryDirectoryEntries {
		return nil, fmt.Errorf("%w: Contents directory response entry count is invalid", ErrInvalidAPIResponse)
	}

	prefix := directoryPath + "/"
	files := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if !validRepositoryPath(entry.Path) || !strings.HasPrefix(entry.Path, prefix) || strings.Contains(strings.TrimPrefix(entry.Path, prefix), "/") {
			return nil, fmt.Errorf("%w: Contents directory entry is not a direct child", ErrInvalidAPIResponse)
		}
		if _, exists := seen[entry.Path]; exists {
			return nil, fmt.Errorf("%w: duplicate Contents directory entry path", ErrInvalidAPIResponse)
		}
		seen[entry.Path] = struct{}{}
		if entry.Path == ".omnigrex/turn-configuration.yaml" &&
			(entry.Type != "file" || entry.Target != nil || entry.SubmoduleGitURL != nil) {
			return nil, fmt.Errorf("%w: turn configuration must be a regular file", ErrInvalidAPIResponse)
		}

		switch entry.Type {
		case "file":
			if entry.Target != nil || entry.SubmoduleGitURL != nil {
				if strings.HasSuffix(entry.Path, ".md") {
					return nil, fmt.Errorf("%w: Markdown Contents directory file entry is not a regular file", ErrInvalidAPIResponse)
				}
				continue
			}
			files = append(files, entry.Path)
		case "dir":
			if entry.Target != nil || entry.SubmoduleGitURL != nil {
				return nil, fmt.Errorf("%w: Contents directory entry is invalid", ErrInvalidAPIResponse)
			}
		case "symlink", "submodule":
			if strings.HasSuffix(entry.Path, ".md") {
				return nil, fmt.Errorf("%w: Markdown Contents directory entry type %q is unsupported", ErrInvalidAPIResponse, entry.Type)
			}
		default:
			return nil, fmt.Errorf("%w: Contents directory entry type is invalid", ErrInvalidAPIResponse)
		}
	}
	sort.Strings(files)
	return files, nil
}

func (client *APIClient) FetchRepositoryFile(ctx context.Context, installationToken, owner, repository, filePath, commitSHA string) ([]byte, error) {
	if err := validateRepository(owner, repository); err != nil {
		return nil, err
	}
	if !validRepositoryPath(filePath) {
		return nil, &ConfigurationError{Cause: ErrInvalidRepositoryPath}
	}
	if !validCommitSHA(commitSHA) {
		return nil, &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}

	var content struct {
		Type     string `json:"type"`
		Path     string `json:"path"`
		Encoding string `json:"encoding"`
		Size     *int64 `json:"size"`
		Content  string `json:"content"`
	}
	requestPath := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repository) + "/contents/" + escapeRepositoryPath(filePath)
	requestPath += "?" + url.Values{"ref": []string{commitSHA}}.Encode()
	if err := client.doJSON(ctx, http.MethodGet, requestPath, installationToken, nil, &content); err != nil {
		return nil, err
	}
	if content.Type != "file" {
		return nil, fmt.Errorf("%w: Contents response type is not file", ErrInvalidAPIResponse)
	}
	if content.Path != filePath {
		return nil, fmt.Errorf("%w: Contents response path does not match request", ErrInvalidAPIResponse)
	}
	if content.Encoding != "base64" {
		return nil, fmt.Errorf("%w: Contents response encoding is not base64", ErrInvalidAPIResponse)
	}
	if content.Size == nil || *content.Size < 0 || *content.Size > MaxRepositoryFileSize {
		return nil, fmt.Errorf("%w: Contents response size is invalid", ErrInvalidAPIResponse)
	}

	maxEncoded := base64.StdEncoding.EncodedLen(MaxRepositoryFileSize)
	if len(content.Content) > maxEncoded+maxEncoded/30+4 {
		return nil, fmt.Errorf("%w: encoded repository file exceeds size limit", ErrInvalidAPIResponse)
	}
	compact := make([]byte, 0, len(content.Content))
	for index := 0; index < len(content.Content); index++ {
		character := content.Content[index]
		if character == '\r' || character == '\n' {
			continue
		}
		compact = append(compact, character)
	}
	if len(compact) > maxEncoded {
		return nil, fmt.Errorf("%w: encoded repository file exceeds size limit", ErrInvalidAPIResponse)
	}
	decoded := make([]byte, base64.StdEncoding.DecodedLen(len(compact)))
	decodedLength, err := base64.StdEncoding.Strict().Decode(decoded, compact)
	if err != nil {
		return nil, fmt.Errorf("%w: Contents response has invalid base64: %v", ErrInvalidAPIResponse, err)
	}
	decoded = decoded[:decodedLength]
	if int64(decodedLength) != *content.Size || decodedLength > MaxRepositoryFileSize {
		return nil, fmt.Errorf("%w: decoded repository file size does not match response", ErrInvalidAPIResponse)
	}
	return decoded, nil
}

func validCommitSHA(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			lower := character | 0x20
			if lower < 'a' || lower > 'f' {
				return false
			}
		}
	}
	return true
}

func validRepositoryPath(value string) bool {
	if value == "" || !utf8.ValidString(value) || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") || strings.Contains(value, "\\") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		for _, character := range segment {
			if unicode.IsControl(character) {
				return false
			}
		}
	}
	return true
}

func escapeRepositoryPath(value string) string {
	segments := strings.Split(value, "/")
	for index := range segments {
		segments[index] = url.PathEscape(segments[index])
	}
	return strings.Join(segments, "/")
}

func validGitRefName(value string) bool {
	if value == "" || strings.TrimSpace(value) != value || value == "@" || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") || strings.HasSuffix(value, ".") || strings.Contains(value, "..") || strings.Contains(value, "@{") || strings.Contains(value, "//") || strings.Contains(value, "\\") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || strings.HasPrefix(segment, ".") || strings.HasSuffix(segment, ".lock") {
			return false
		}
	}
	for _, character := range value {
		if unicode.IsControl(character) || unicode.IsSpace(character) || strings.ContainsRune("~^:?*[", character) {
			return false
		}
	}
	return true
}
