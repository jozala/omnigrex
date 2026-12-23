package github

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/createworkitem"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// Recovery implements integration.Provider: the credential-free GitHub
// Recovery of the recovered Turn, from what the platform persisted and never
// from a live registration: its Work Item as WorkflowID, its Role, the
// Issue's repository and Issue, and the Change Proposal the Turn worked on
// at its pinned head, if any, so that a submit_review reconciles against
// it; the recovery ports, which return the reservation's publication
// evidence beside the core's; and the recovery grant of the Turn's Role. A
// reservation of a GitHub tool must be one that mcpgithub.ValidRecovery
// admits for the recovered scope before the tool reconciles it, and the
// GitHub tools check it again; complete_stage checks its own reservation
// against the Work Item it names, and the clarification group its
// reservations against the Work Item's collaboration.
func (provider *Integration) Recovery(turn integration.TurnRecovery) (mcp.MutationRecovery, error) {
	subject, err := linkedTo(turn.WorkItem)
	if err != nil {
		return mcp.MutationRecovery{}, fmt.Errorf("%w: %w", mcp.ErrInvalidMutationReconciliation, err)
	}
	github := mcpgithub.Recovery{
		WorkflowID: turn.WorkItem.ID, Role: turn.Role,
		Repository: mcpgithub.RepositoryScope{ID: subject.Repository.ID, Owner: subject.Repository.Owner, Name: subject.Repository.Name},
		WorkItem:   repository.WorkItemName(subject.Number),
		Issue:      mcpgithub.IssueScope{ID: subject.Issue.ID, Number: subject.Issue.Number},
	}
	if len(turn.ChangeProposal) != 0 {
		proposal, err := DecodePullRequest(turn.ChangeProposal)
		if err != nil {
			return mcp.MutationRecovery{}, fmt.Errorf("%w: %w", mcp.ErrInvalidMutationReconciliation, err)
		}
		// The Turn's intent pins the Change Proposal's identity and head
		// with the head and base branches its request froze, those of the
		// association or of the read that adopted the Pull Request (V7 r2
		// M9), so a recovered mutation reconciles against the branches the
		// Turn worked on. A Change Proposal whose refs were never read heads
		// the Work Item's branch, as the core's Change Proposal
		// reads find it, and has no base to reconcile an open_pr against.
		// The Reviewer App's actor ID is not known here: the review's
		// operation marker, which names the Work Item, the Participant, and
		// the operation, binds it to the Turn.
		id := strconv.FormatInt(proposal.ID, 10)
		head := proposal.HeadRef
		if head == "" {
			head = branch(subject)
		}
		github.ChangeProposal = &mcpgithub.RecoveredChangeProposal{
			ID: id, HeadRef: head, BaseRef: proposal.BaseRef, PullRequestID: proposal.ID, PullRequestNumber: proposal.Number,
		}
		github.TurnChangeProposalID, github.ExpectedHeadSHA = id, turn.Head
	}
	scope := turn.Scope
	scope.Context = recoveryContext{github: github}
	recovery := mcp.MutationRecovery{
		Scope:        scope,
		Ports:        recoveryPorts{RecoveryPorts: turn.Ports, publication: turn.Publication},
		AllowedTools: mcpgithub.RecoveryGrant(turn.Policies, turn.Role),
	}
	if !coreReconciliation(turn.Reservation.ToolName) && !mcpgithub.ValidRecovery(turn.Policies, recovery.Scope, recovery.Ports, turn.Reservation) {
		return mcp.MutationRecovery{}, fmt.Errorf("%w: the recovery scope does not admit the reservation %s", mcp.ErrInvalidMutationReconciliation, turn.Reservation.ID)
	}
	return recovery, nil
}

// coreReconciliation reports whether a tool reconciles its reservations
// against the coordinator's own records rather than GitHub: complete_stage,
// create_work_item, and the mutations of the clarification group.
func coreReconciliation(tool string) bool {
	switch tool {
	case completestage.ToolName, createworkitem.ToolName, mcp.ToolRequestClarification, mcp.ToolResolveClarification, mcp.ToolAssessHumanInput:
		return true
	}
	return false
}

// recoveryContext is the capability context of a recovered Turn: its GitHub
// Recovery, whose Work Item owns the Turn's collaboration records.
type recoveryContext struct{ github mcpgithub.Recovery }

func (context recoveryContext) CloneCapabilityContext() mcp.CapabilityContext {
	return recoveryContext{github: context.github.Clone()}
}

func (context recoveryContext) GitHubRecovery() mcpgithub.Recovery { return context.github.Clone() }

// ClarificationScope names the Work Item that owns the recovered Turn's
// collaboration records; recovery has no question revision.
func (context recoveryContext) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.github.WorkflowID}
}

// recoveryPorts are the ports of a recovered Turn: the core's, which read
// what the Turn recorded and never record, and the publication evidence of
// the reservation being reconciled, which the GitHub tools reconcile from.
// The platform persists it as a *mcpgithub.PublicationRecord; a binding
// that has none leaves it nil, and the GitHub tools then refuse to
// reconcile.
type recoveryPorts struct {
	integration.RecoveryPorts
	publication mcp.PublishedMutation
}

var (
	_ mcpgithub.RecoveredMutationPorts = recoveryPorts{}
	_ mcpgithub.ConversationPorts      = recoveryPorts{}
)

// RecordNativeReview records a review of the recovered Turn that
// reconciliation found.
func (ports recoveryPorts) RecordNativeReview(ctx context.Context, operation string, review githubapi.ReviewRequest, pullRequest int64) error {
	return ports.RecordReview(ctx, operation, review.Body, submittedReview(review), pullRequest)
}

func (ports recoveryPorts) RecoveredMutation(id string) (mcpgithub.PublicationRecord, bool) {
	record, ok := ports.publication.(*mcpgithub.PublicationRecord)
	if !ok || record == nil || record.ID != id {
		return mcpgithub.PublicationRecord{}, false
	}
	return *record, true
}
