package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// branch is the branch of workItem, the head branch of the Change Proposal
// that its Turns open: omnigrex/w-<number>.
func branch(workItem integration.WorkItemReference) string {
	return BranchPrefix + branchName(workItem.Number)
}

// branchName is how a branch, a path, or a commit message names the Work
// Item of number (UI-Q32): its reference in lower case, such as w-12.
func branchName(number int64) string { return strings.ToLower(repository.WorkItemName(number)) }

// CollaborationChannel implements integration.Provider: a Work Item's
// collaboration is on its Linked Issue (decision 0055), and without one on a
// channel of the Work Item alone, which no comment reaches.
func (provider *Integration) CollaborationChannel(_ context.Context, workItem integration.WorkItemReference) (repository.CollaborationChannel, error) {
	subject, err := inRepository(workItem)
	if err != nil {
		return repository.CollaborationChannel{}, err
	}
	if !linked(subject) {
		return repository.CollaborationChannel{Provider: identity.Name, ID: "work-items/" + subject.ID}, nil
	}
	return identity.IssueChannel(subject.Repository.ID, subject.Issue.ID)
}

// Repository implements integration.Provider: a Turn clones the Issue's
// repository from the Git remote with the Developer App's credential, from
// its default branch at its current commit, and starts on the Work Item's
// branch.
func (provider *Integration) Repository(ctx context.Context, workItem integration.WorkItemReference, redact func(string)) (turnexecution.Repository, error) {
	subject, err := inRepository(workItem)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	repository := subject.Repository
	credential, err := provider.credential(ctx, repository)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	redact(credential)
	defaultBranch, err := provider.config.GitHub.ResolveDefaultBranch(ctx, credential, repository.Owner, repository.Name)
	if err != nil {
		return turnexecution.Repository{}, fmt.Errorf("resolve the default branch: %w", err)
	}
	url, err := provider.config.RemoteBase.RepositoryURL(repository.Owner, repository.Name)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	return turnexecution.Repository{
		URL: url, Credential: credential, DefaultBranch: defaultBranch.Name, DefaultRevision: defaultBranch.CommitSHA, InitialBranch: branch(subject),
	}, nil
}

// RepositoryCredential implements integration.Provider: the Developer App's
// credential of the Issue's repository.
func (provider *Integration) RepositoryCredential(ctx context.Context, workItem integration.WorkItemReference) (string, error) {
	subject, err := inRepository(workItem)
	if err != nil {
		return "", err
	}
	return provider.credential(ctx, subject.Repository)
}

// TurnContent implements integration.Provider: it renders the inputs that a
// Turn's Stage takes from GitHub (Q17). The review input is the triggering
// review with its inline comments, read now, bounded; the comment input is
// the text of the triggering action, frozen with the activation's request; and the change_proposal input names the Pull Request at its head.
// A Turn on the Work Item's existing branch learns of the Pull Requests from
// it that were closed without being merged, so it keeps only what it should
// (V5 r2 E5). A Turn that takes no review reads nothing. The reads use the
// credential of the launch's reads, when the prompt has them.
func (provider *Integration) TurnContent(ctx context.Context, opened integration.Reads, work integration.TurnWork) (integration.TurnContent, error) {
	subject, err := inRepository(work.WorkItem)
	if err != nil {
		return integration.TurnContent{}, err
	}
	trigger, err := DecodeTriggerInput(work.TriggerInput)
	if err != nil {
		return integration.TurnContent{}, err
	}
	content := integration.TurnContent{
		Inputs: map[string]string{
			definition.InputChangeProposal: "- Change Proposal: the Work Item has no open Change Proposal; open one with open_pr if the Stage calls for one.\n",
		},
	}
	if len(work.ChangeProposal) != 0 {
		pullRequest, err := DecodePullRequest(work.ChangeProposal)
		if err != nil {
			return integration.TurnContent{}, err
		}
		content.ChangeProposal = fmt.Sprintf("Pull Request #%d at head %s", pullRequest.Number, work.Head)
		content.Inputs[definition.InputChangeProposal] = "- Change Proposal: " + content.ChangeProposal + ".\n"
	}
	prompt := &turnReads{provider: provider, subject: subject}
	// The launch's reads carry the credential it resolved, which the
	// prompt reuses, so it resolves none of its own (read parity).
	if launched, ok := opened.(*reads); ok && launched.subject.Repository.ID == subject.Repository.ID {
		prompt.credential = launched.credential
	}
	if slices.Contains(work.Sources, definition.InputComment) && trigger.Command != nil {
		content.Inputs[definition.InputComment] = commandEntry(*trigger.Command)
	}
	if slices.Contains(work.Sources, InputReview) && trigger.Review != nil {
		if content.Inputs[InputReview], err = prompt.reviewEntry(ctx, *trigger.Review); err != nil {
			return integration.TurnContent{}, err
		}
	}
	if work.BranchHead != "" {
		var text strings.Builder
		fmt.Fprintf(&text, "\nThe Work Item's branch %s already exists at head %s, from earlier work; this Turn works on it, and the Work Item has no open Change Proposal.\n", branch(subject), work.BranchHead)
		for _, number := range work.Closed {
			fmt.Fprintf(&text, "Pull Request #%d from it was closed without being merged; review that history and revert what should not be kept before you open a new Change Proposal.\n", number)
		}
		content.Branch = text.String()
	}
	return content, nil
}

// SuppliedInputs implements integration.Provider: an action supplies the
// comment input, and a review the review input.
func (provider *Integration) SuppliedInputs(triggerInput json.RawMessage) ([]string, error) {
	trigger, err := DecodeTriggerInput(triggerInput)
	if err != nil {
		return nil, err
	}
	var sources []string
	if trigger.Command != nil {
		sources = append(sources, definition.InputComment)
	}
	if trigger.Review != nil {
		sources = append(sources, InputReview)
	}
	return sources, nil
}

// DescribeLoss implements integration.Provider in the words of the Pull
// Requests of the Issue's branch.
func (provider *Integration) DescribeLoss(loss integration.ChangeProposalLoss) (string, error) {
	switch {
	case loss.Adopted:
		subject, err := inRepository(loss.WorkItem)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("The Change Proposal that Turn request %s adopted at head %s is no longer the one open Pull Request of the branch %s.",
			loss.Request, loss.Head, branch(subject)), nil
	case loss.State == integration.ChangeProposalMerged:
		return fmt.Sprintf("Pull Request #%d was merged.", loss.Number), nil
	case loss.State == integration.ChangeProposalClosed:
		return fmt.Sprintf("Pull Request #%d was closed.", loss.Number), nil
	}
	return fmt.Sprintf("the Pull Request is no longer the Work Item's Change Proposal: Pull Request #%d", loss.Number), nil
}

// SameChangeProposal implements integration.Provider: two references name
// the same Pull Request when its identity and number agree, whatever refs
// they record.
func (provider *Integration) SameChangeProposal(recorded, observed json.RawMessage) bool {
	if len(recorded) == 0 {
		return false
	}
	left, err := DecodePullRequest(recorded)
	if err != nil {
		return false
	}
	right, err := DecodePullRequest(observed)
	return err == nil && left.ID == right.ID && left.Number == right.Number
}
