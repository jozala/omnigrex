package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// CITargetMapping is read provenance, never review or mutation authority.
// Only a fresh successful verification grants TestMergeSHA. Historical head
// reads remain possible when the current PR has moved, but no alternate target
// is granted in that case. Every new diagnostic request must reverify mapping.
type CITargetMapping struct {
	RepositoryID      int64  `json:"repository_id"`
	PullRequestID     int64  `json:"pull_request_id,omitempty"`
	PullRequestNumber int    `json:"pull_request_number,omitempty"`
	ReviewedHead      string `json:"reviewed_head"`
	// BaseSHA is only the independently observed live branch tip.
	BaseSHA string `json:"base_sha,omitempty"`
	BaseRef string `json:"base_ref,omitempty"`
	// TestMergeBaseSHA records validated merge-object provenance, not read authority.
	TestMergeBaseSHA string              `json:"test_merge_base_sha,omitempty"`
	TestMergeSHA     string              `json:"test_merge_sha,omitempty"`
	State            string              `json:"state"`
	ObservedAt       time.Time           `json:"observed_at"`
	Failures         []CIEvidenceFailure `json:"failures,omitempty"`
}

// VerifyCITarget verifies both GitHub's live PR mapping and the actual merge
// commit's parents against a freshly read target branch. A queue/group commit
// or a merge checkout mentioned only in workflow text is not authority.
func (client *APIClient) VerifyCITarget(ctx context.Context, token, owner, repository string, repoID, prID int64, number int, head, headRef, baseRef string) CITargetMapping {
	mapping := CITargetMapping{RepositoryID: repoID, PullRequestID: prID, PullRequestNumber: number, ReviewedHead: head, State: "head_only", ObservedAt: time.Now().UTC()}
	fail := func(err error) CITargetMapping {
		mapping.State = "unavailable"
		mapping.Failures = []CIEvidenceFailure{evidenceFailure("test_merge_mapping", err)}
		return mapping
	}
	reject := func(state, code string) CITargetMapping {
		mapping.State = state
		mapping.Failures = []CIEvidenceFailure{{Operation: "test_merge_mapping", Code: code}}
		return mapping
	}
	if !validCommitSHA(head) || repoID <= 0 {
		return fail(ErrInvalidAPIResponse)
	}
	if number == 0 {
		return mapping
	}
	pr, err := client.GetPullRequest(ctx, token, owner, repository, number)
	if err != nil {
		return fail(err)
	}
	if pr.ID != prID || pr.Head.SHA != head || pr.Head.Ref != headRef || pr.Base.Ref != baseRef || pr.Base.Repository == nil || pr.Base.Repository.ID != repoID || pr.Base.Repository.FullName != owner+"/"+repository {
		return reject("stale", "mapping_changed")
	}
	mapping.BaseRef = pr.Base.Ref
	if pr.State != "open" || pr.Merged {
		return reject("stale", "pull_request_not_open")
	}
	if pr.Mergeable == nil {
		mapping.Failures = []CIEvidenceFailure{{Operation: "test_merge_mapping", Code: "mergeability_pending"}}
		return mapping
	}
	if !*pr.Mergeable {
		// A known unmergeable PR has no alternate target. Preserve the
		// existing head-only CI policy; merge readiness is independent.
		return mapping
	}
	if pr.MergeCommitSHA == nil || !validCommitSHA(*pr.MergeCommitSHA) || *pr.MergeCommitSHA == head {
		mapping.Failures = []CIEvidenceFailure{{Operation: "test_merge_mapping", Code: "test_merge_unavailable"}}
		return mapping
	}
	root := fmt.Sprintf("/repos/%s/%s", url.PathEscape(owner), url.PathEscape(repository))
	var branch struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	err = client.doJSON(ctx, http.MethodGet, root+"/branches/"+url.PathEscape(baseRef), token, nil, &branch)
	if err != nil {
		return fail(err)
	}
	if branch.Name != baseRef || !validCommitSHA(branch.Commit.SHA) {
		return reject("stale", "mapping_changed")
	}
	mapping.BaseSHA = branch.Commit.SHA
	var commit struct {
		SHA     string `json:"sha"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	err = client.doJSON(ctx, http.MethodGet, root+"/git/commits/"+*pr.MergeCommitSHA, token, nil, &commit)
	if err != nil {
		return fail(err)
	}
	if commit.SHA != *pr.MergeCommitSHA || len(commit.Parents) != 2 || !validCommitSHA(commit.Parents[0].SHA) || !validCommitSHA(commit.Parents[1].SHA) || commit.Parents[1].SHA != head {
		return reject("conflicting", "merge_parents_mismatch")
	}
	mapping.TestMergeBaseSHA = commit.Parents[0].SHA
	if commit.Parents[0].SHA != branch.Commit.SHA {
		// Compare immutable commits, with a bounded commit list. The reported
		// base and merge base must both be the requested first parent; ahead
		// with no missing base commits proves reachability, not just distance.
		var comparison struct {
			Status   string `json:"status"`
			AheadBy  *int   `json:"ahead_by"`
			BehindBy *int   `json:"behind_by"`
			Total    *int   `json:"total_commits"`
			Base     struct {
				SHA string `json:"sha"`
			} `json:"base_commit"`
			MergeBase struct {
				SHA string `json:"sha"`
			} `json:"merge_base_commit"`
		}
		path := root + "/compare/" + commit.Parents[0].SHA + "..." + branch.Commit.SHA + "?per_page=1"
		if err := client.doJSON(ctx, http.MethodGet, path, token, nil, &comparison); err != nil {
			if errors.Is(err, ErrInvalidAPIResponse) {
				return reject("unavailable", "ancestry_malformed")
			}
			return reject("unavailable", "ancestry_unavailable")
		}
		if comparison.Base.SHA != commit.Parents[0].SHA || !validCommitSHA(comparison.MergeBase.SHA) || comparison.AheadBy == nil || comparison.BehindBy == nil || comparison.Total == nil || *comparison.AheadBy < 0 || *comparison.BehindBy < 0 || *comparison.Total < 0 {
			return reject("unavailable", "ancestry_malformed")
		}
		switch comparison.Status {
		case "ahead":
			if comparison.MergeBase.SHA != commit.Parents[0].SHA || *comparison.BehindBy != 0 || *comparison.AheadBy <= 0 || *comparison.Total != *comparison.AheadBy {
				return reject("unavailable", "ancestry_malformed")
			}
		case "behind", "diverged":
			return reject("conflicting", "base_ancestry_mismatch")
		default:
			return reject("unavailable", "ancestry_malformed")
		}
	}
	// Reobserve after reading the merge object: do not combine different live PR
	// mappings. Future requests repeat this verification, invalidating cursors
	// whose actual authorized commit no longer belongs to the current mapping.
	fresh, err := client.GetPullRequest(ctx, token, owner, repository, number)
	if err != nil {
		return fail(err)
	}
	if fresh.ID != pr.ID || fresh.Head.SHA != head || fresh.Head.Ref != headRef || fresh.Base.SHA != pr.Base.SHA || fresh.Base.Ref != baseRef || fresh.Base.Repository == nil || fresh.Base.Repository.ID != repoID || fresh.Base.Repository.FullName != owner+"/"+repository || fresh.MergeCommitSHA == nil || *fresh.MergeCommitSHA != *pr.MergeCommitSHA || fresh.Mergeable == nil || !*fresh.Mergeable || fresh.Merged || fresh.State != "open" {
		return reject("stale", "mapping_changed")
	}
	// PR base.sha can lag the live target tip. Reobserve the independent branch
	// too: an advance while reading the merge object invalidates its provenance.
	var freshBranch struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := client.doJSON(ctx, http.MethodGet, root+"/branches/"+url.PathEscape(baseRef), token, nil, &freshBranch); err != nil {
		return fail(err)
	}
	if freshBranch.Name != baseRef || freshBranch.Commit.SHA != branch.Commit.SHA {
		return reject("stale", "mapping_changed")
	}
	mapping.TestMergeSHA = *pr.MergeCommitSHA
	mapping.State = "verified"
	return mapping
}

// GetCheckRunMetadata is used to authorize the reported commit before fetching
// diagnostic bodies. The underlying repository endpoint validates resource ID.
func (client *APIClient) GetCheckRunMetadata(ctx context.Context, token, owner, repository string, id int64) (CheckRun, error) {
	if err := validateRepository(owner, repository); err != nil {
		return CheckRun{}, err
	}
	if id <= 0 {
		return CheckRun{}, ErrInvalidAPIResponse
	}
	check, _, err := client.getCheckRun(ctx, token, owner, repository, id)
	return check, err
}

// CICursorReadHead returns only a head already authorized by the orchestrator.
// The endpoint still validates the cursor kind, resource, attempt and offsets.
func CICursorReadHead(cursor string, mapping CITargetMapping) (string, error) {
	if cursor == "" {
		return mapping.ReviewedHead, nil
	}
	decoded, err := decodeCICursor(cursor)
	if err != nil {
		return "", &ConfigurationError{Cause: err}
	}
	if decoded.RepoID != mapping.RepositoryID || decoded.Head != mapping.ReviewedHead && (mapping.State != "verified" || decoded.Head != mapping.TestMergeSHA) {
		return "", &ConfigurationError{Cause: fmt.Errorf("stale continuation")}
	}
	return decoded.Head, nil
}
