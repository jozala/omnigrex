package github

import (
	"encoding/json"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
)

// Repository is a GitHub repository by identity and current name.
type Repository struct {
	ID    int64  `json:"id"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// Issue is the GitHub Issue of a Work Item.
type Issue struct {
	ID     int64 `json:"id"`
	Number int64 `json:"number"`
}

// Subject is the GitHub provider's reference to a Work Item, its
// integration.WorkItemReference.Subject (Q21): the Issue the Work Item is
// for, in its repository.
type Subject struct {
	Integration string     `json:"integration"`
	Repository  Repository `json:"repository"`
	Issue       Issue      `json:"issue"`
}

// NewSubject is the subject of an Issue.
func NewSubject(repository Repository, issue Issue) Subject {
	return Subject{Integration: identity.Name, Repository: repository, Issue: issue}
}

// DecodeSubject decodes the subject of a Work Item of the GitHub provider.
func DecodeSubject(raw json.RawMessage) (Subject, error) {
	var decoded Subject
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Integration != identity.Name || decoded.Repository.ID <= 0 || decoded.Issue.Number <= 0 {
		return Subject{}, fmt.Errorf("the Work Item subject %s is not a GitHub Issue", raw)
	}
	return decoded, nil
}

// Reference is the Work Item reference of the subject: its encoding and the
// Work Item's neutral identity, which the Issue's repository and Issue
// identities derive, so that a renamed repository or a transferred number
// keeps it.
func (subject Subject) Reference() (integration.WorkItemReference, error) {
	encoded, err := json.Marshal(subject)
	if err != nil {
		return integration.WorkItemReference{}, err
	}
	key := fmt.Sprintf("%s:%d:issue:%d", identity.Name, subject.Repository.ID, subject.Issue.ID)
	return integration.WorkItemReference{ID: integration.WorkItemID(key), Subject: encoded}, nil
}

// ChangeProposalReference is the provider's reference of the Change
// Proposal that a trigger concerns (integration.Trigger.ChangeProposal):
// the Pull Request a review is on or a label was added to, the one a
// command was commented on, named only by its number, or the branch a push
// updated, in the repository of the occurrence.
type ChangeProposalReference struct {
	Repository Repository `json:"repository"`
	ID         int64      `json:"id,omitempty"`
	Number     int64      `json:"number,omitempty"`
	HeadRef    string     `json:"head_ref"`
}

// DecodeChangeProposalReference decodes a trigger's Change Proposal
// reference.
func DecodeChangeProposalReference(raw json.RawMessage) (ChangeProposalReference, error) {
	var decoded ChangeProposalReference
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Repository.ID <= 0 || decoded.HeadRef == "" && decoded.Number <= 0 {
		return ChangeProposalReference{}, fmt.Errorf("%w: the Change Proposal reference %s names no GitHub Pull Request or branch", integration.ErrInvalidTrigger, raw)
	}
	return decoded, nil
}
