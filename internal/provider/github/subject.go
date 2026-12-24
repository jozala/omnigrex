package github

import (
	"encoding/json"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Repository is a GitHub repository by identity and current name.
type Repository = repository.CodeRepository

// Issue is a GitHub Issue, as the Linked Issue of a Work Item.
type Issue = repository.LinkedIssue

// inRepository checks that workItem names its GitHub repository, which every
// operation of the provider on a Work Item needs, and returns it.
func inRepository(workItem integration.WorkItemReference) (integration.WorkItemReference, error) {
	if workItem.Repository.ID <= 0 {
		return integration.WorkItemReference{}, fmt.Errorf("the Work Item %s has no GitHub repository", workItem.ID)
	}
	return workItem, nil
}

// linkedTo checks that workItem also names its Linked Issue, which only an
// operation on that Issue needs (UI-Q15).
func linkedTo(workItem integration.WorkItemReference) (integration.WorkItemReference, error) {
	if workItem.Repository.ID <= 0 || !linked(workItem) {
		return integration.WorkItemReference{}, fmt.Errorf("the Work Item %s has no Linked Issue on GitHub", workItem.ID)
	}
	return workItem, nil
}

// linked reports whether workItem has a Linked Issue.
func linked(workItem integration.WorkItemReference) bool {
	return workItem.Issue.ID > 0 && workItem.Issue.Number > 0
}

// subjectNoun is how a text of Omnigrex calls what it is about: the Linked
// Issue that the text is a comment on, or the Work Item without one, whose
// conversation alone holds the text.
func subjectNoun(workItem integration.WorkItemReference) string {
	if linked(workItem) {
		return "Issue"
	}
	return "Work Item"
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
