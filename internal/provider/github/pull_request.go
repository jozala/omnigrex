package github

import (
	"encoding/json"
	"fmt"

	"github.com/jozala/omnigrex/internal/provider/github/identity"
)

// The descriptions of the member on of the triggers and actions that fire
// or act on the Work Item's Issue or on its Change Proposal, its Pull
// Request (Q16, plan section 3.8).
const (
	triggerTarget = "Where a github_label trigger fires (Q16): issue, the Work Item's Issue, without it, or change_proposal, the Work Item's current Change Proposal."
	actionTarget  = "Where the action acts: issue, the Work Item's Issue, without it, or change_proposal, the Work Item's current Change Proposal; without a Change Proposal the action is skipped."
)

// PullRequest is the GitHub provider's reference of a Work Item's Change
// Proposal, which a change_proposal_published declaration associates with
// the Work Item (Q20) and which the core stores opaquely
// (repository.WorkItem.ChangeProposal). HeadRef, BaseRef, and
// BaseRepositoryID are the head and base branches and the base repository
// the Pull Request was opened with (open_pr), the durable values every read
// of its checks verifies it against (decision D2); a reference of a Pull
// Request that the Turn did not open carries those of the reference it was
// bound to, and leaves them empty without one. URL is the address at which
// people open the Pull Request, as GitHub gives it.
type PullRequest struct {
	ID               int64  `json:"pull_request_id"`
	Number           int64  `json:"number"`
	HeadRef          string `json:"head_ref,omitempty"`
	BaseRef          string `json:"base_ref,omitempty"`
	BaseRepositoryID int64  `json:"base_repository_id,omitempty"`
	URL              string `json:"url,omitempty"`
}

type pullRequestReference struct {
	Integration string `json:"integration"`
	PullRequest
}

// EncodePullRequest returns the Change Proposal reference of a Pull Request.
func EncodePullRequest(pullRequest PullRequest) ([]byte, error) {
	return json.Marshal(pullRequestReference{Integration: identity.Name, PullRequest: pullRequest})
}

// numberedPullRequest holds the members that the Change Proposal reference of
// the Pull Request number has.
func numberedPullRequest(number int64) ([]byte, error) {
	return json.Marshal(map[string]any{"integration": identity.Name, "number": number})
}

// DecodePullRequest reads a Change Proposal reference of the GitHub
// provider.
func DecodePullRequest(reference []byte) (PullRequest, error) {
	var decoded pullRequestReference
	if err := json.Unmarshal(reference, &decoded); err != nil || decoded.Integration != identity.Name || decoded.ID <= 0 || decoded.Number <= 0 {
		return PullRequest{}, fmt.Errorf("the Change Proposal reference %s is not a GitHub Pull Request", reference)
	}
	return decoded.PullRequest, nil
}
