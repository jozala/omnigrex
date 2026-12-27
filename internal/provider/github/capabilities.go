package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/createworkitem"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/getplan"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/listworkitems"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Capabilities is the MCP tool set that the gateway of the configurable
// coordinator's Turns serves: the GitHub group of github and the
// coordinator's own Tools. The built-in Role Policy grants no tool outside
// it.
func Capabilities(github *mcpgithub.Provider) ([]mcp.Capability, error) {
	own, err := Tools(github)
	if err != nil {
		return nil, err
	}
	return append(github.Capabilities(), own...), nil
}

// Tools are the coordinator's own MCP tools beside the GitHub group of
// github: complete_stage, through which every Turn declares its Stage
// outcome (Q5) and which observes the Change Proposal evidence through
// github, create_work_item, through which a Dispatcher starts Work Items
// (M7-Q13), list_work_items, through which it reads their state (M7-Q28),
// get_plan, through which every Role reads its Work Item's plans and the
// Pinned plans it was started under (M7-Q34, Q42), get_work_item and
// list_conversation, through which it reads its Work Item and the
// conversation about it (decision 0103), and the clarification
// group, through which a Stage asks a human
// on the Work Item's Issue, reads what was asked and answered, assesses the
// delivered answers, and resolves its rounds (decision 0055). The
// clarification group publishes on GitHub through github, and its Turn
// ports are the coordinator's (integration.TurnPorts).
func Tools(github *mcpgithub.Provider) ([]mcp.Capability, error) {
	if github == nil {
		return nil, fmt.Errorf("%w: the coordinator's tools need the GitHub capability provider", mcp.ErrInvalidConfiguration)
	}
	stage, err := completestage.New(stageEvidence{github: github})
	if err != nil {
		return nil, err
	}
	create, err := createworkitem.New(stageEvidence{github: github})
	if err != nil {
		return nil, err
	}
	plans, err := getplan.New(stageEvidence{github: github})
	if err != nil {
		return nil, err
	}
	list, err := listworkitems.New(stageEvidence{github: github})
	if err != nil {
		return nil, err
	}
	workItem, err := workitem.Capabilities(stageEvidence{github: github})
	if err != nil {
		return nil, err
	}
	group, err := clarification.Capabilities(clarification.Config{Channel: github, BindRequestDefinition: clarification.BindQuestionLimit})
	if err != nil {
		return nil, err
	}
	tools := append([]mcp.Capability{stage, create, plans, list}, workItem...)
	for _, name := range []string{mcp.ToolRequestClarification, mcp.ToolGetCollaborationRecord, mcp.ToolAssessHumanInput, mcp.ToolResolveClarification} {
		tools = append(tools, group[name])
	}
	return tools, nil
}

// stageEvidence is what complete_stage reads through the GitHub group
// (completestage.Provider).
type stageEvidence struct {
	github *mcpgithub.Provider
}

var (
	_ completestage.Provider  = stageEvidence{}
	_ createworkitem.Provider = stageEvidence{}
	_ listworkitems.Provider  = stageEvidence{}
	_ getplan.Provider        = stageEvidence{}
	_ workitem.Provider       = stageEvidence{}
)

func (evidence stageEvidence) ValidateInvocation(invocation mcp.Invocation, tool mcp.ToolDefinition) error {
	return evidence.github.ValidateInvocation(invocation, tool)
}

// WorkItem names the Work Item of a scope: a live Turn's scope names it as
// its GitHub WorkflowID, and a recovered Turn's scope as its GitHub
// Recovery's.
func (stageEvidence) WorkItem(scope mcp.ToolScope) string {
	workItem := mcpgithub.TurnScopeOf(scope).WorkflowID
	if recovery, recovered := mcpgithub.RecoveryOf(scope); recovered {
		workItem = recovery.WorkflowID
	}
	return workItem
}

// RefreshedDefaultBranch is the default-branch commit that the Turn's latest
// refresh_default_branch installed in its workspace, or "" for none.
func (evidence stageEvidence) RefreshedDefaultBranch(scope mcp.ToolScope) string {
	return evidence.github.RefreshedDefaultBranch(scope)
}

// ObserveChangeProposal observes the Pull Request this Turn's own
// publications opened or restored, or else the one that the Turn is bound to,
// the Work Item's Change Proposal, such as in a fix after a change request, or
// one it adopted (Q20): its current state through the Role Policy's credential
// for complete_stage, the head Omnigrex published for the Turn, and for any
// other head whether Omnigrex published it for the Work Item. Its reference
// carries the refs open_pr verified, or the bound reference's (boundPorts).
func (evidence stageEvidence) ObserveChangeProposal(ctx context.Context, invocation mcp.Invocation) (definition.ChangeProposalEvidence, error) {
	scope := invocation.Scope
	published, publishedHead := evidence.github.PublishedPullRequest(scope), evidence.github.PublishedHead(scope)
	reference := PullRequest{}
	if published != nil {
		// open_pr opened it from the Turn's branch onto the default branch
		// of the Turn's repository, and verified both.
		turn := mcpgithub.TurnScopeOf(scope)
		reference.HeadRef, reference.BaseRef, reference.BaseRepositoryID = turn.Branch, turn.DefaultBranch, turn.Repository.ID
	}
	if bound := mcpgithub.TurnScopeOf(scope); published == nil && bound.PullRequest != nil {
		if publishedHead == bound.HeadSHA {
			// The Turn published nothing: the bound head is not its own.
			publishedHead = ""
		}
		pullRequest := *bound.PullRequest
		published = &pullRequest
		if ports, ok := invocation.Ports.(boundPorts); ok {
			if bound, found := ports.BoundChangeProposal(); found && bound.ID == pullRequest.ID && bound.Number == pullRequest.Number {
				reference.HeadRef, reference.BaseRef, reference.BaseRepositoryID = bound.HeadRef, bound.BaseRef, bound.BaseRepositoryID
			}
		}
	}
	if published == nil {
		return definition.ChangeProposalEvidence{}, nil
	}
	observation, err := evidence.github.Observe(ctx, invocation)
	if err != nil {
		return definition.ChangeProposalEvidence{}, err
	}
	pullRequest, err := observation.PullRequest(ctx, published.Number)
	if err != nil {
		return definition.ChangeProposalEvidence{}, err
	}
	if pullRequest.ID != published.ID {
		return definition.ChangeProposalEvidence{}, nil
	}
	reference.ID, reference.Number, reference.URL = published.ID, published.Number, pullRequest.HTMLURL
	encoded, err := EncodePullRequest(reference)
	if err != nil {
		return definition.ChangeProposalEvidence{}, err
	}
	observed := definition.ChangeProposalEvidence{
		Associated: true, Open: pullRequest.State == "open" && !pullRequest.Merged,
		Head: pullRequest.Head.SHA, PublishedHead: publishedHead, Reference: encoded,
	}
	if observed.Open && observed.Head != publishedHead {
		heads, ok := invocation.Ports.(mcpgithub.PublishedHeadPorts)
		if !ok {
			return definition.ChangeProposalEvidence{}, mcp.ErrToolDependency
		}
		if observed.PublishedEarlier, err = heads.HasPublishedHead(ctx, observed.Head); err != nil {
			return definition.ChangeProposalEvidence{}, err
		}
	}
	return observed, nil
}

// boundPorts are the ports of a Turn bound to a Change Proposal (Q20): the
// reference of the Pull Request the Turn is bound to, with the refs its Turn
// request carries. A Turn of a Work Item without an association is bound to
// the Change Proposal it adopted, with the refs of the GitHub read that
// adopted it, so a declaration that publishes it associates them as one
// that open_pr opened does (decision D2, V5 r4 K1). Ports without them
// leave the refs of a bound Pull Request empty.
type boundPorts interface {
	BoundChangeProposal() (reference PullRequest, bound bool)
}

// Capabilities implements integration.Provider: the GitHub Scope of the
// Turn's Work Item in its repository, on the Change Proposal it works on with
// the head branch its launch read, or else on the Work Item's branch, which
// exists when the Turn works on its existing head (V5 r2 E5), and the
// GitHub ports around the core's.
func (provider *Integration) Capabilities(turn integration.TurnCapabilities) (mcp.CapabilityContext, mcp.TurnPorts, error) {
	if turn.Ports == nil {
		return nil, nil, errors.New("the Turn's capabilities need the core's ports")
	}
	subject, err := inRepository(turn.Work.WorkItem)
	if err != nil {
		return nil, nil, err
	}
	scope := mcpgithub.Scope{
		WorkflowID: turn.Work.WorkItem.ID, Role: turn.Role, AgentProfileName: turn.Profile, RoleDisplayName: turn.RoleDisplayName,
		Repository: mcpgithub.RepositoryScope{ID: subject.Repository.ID, Owner: subject.Repository.Owner, Name: subject.Repository.Name},
		WorkItem:   repository.WorkItemName(subject.Number),
		Issue:      closedIssue(subject, turn.Work.ClosesIssue), OpenIssue: closedIssue(subject, !turn.Work.ClosesIssue),
		Branch: branch(subject), DefaultBranch: turn.DefaultBranch, HeadSHA: turn.Revision, TurnCreatedAt: turn.CreatedAt,
	}
	ports := turnPorts{TurnPorts: turn.Ports, platform: turn.Platform}
	if len(turn.Work.ChangeProposal) != 0 {
		pullRequest, err := DecodePullRequest(turn.Work.ChangeProposal)
		if err != nil {
			return nil, nil, err
		}
		scope.PullRequest = &mcpgithub.PullRequestScope{ID: pullRequest.ID, Number: pullRequest.Number}
		scope.Branch, scope.BranchExists, scope.HeadSHA = turn.HeadBranch, true, turn.Work.Head
		ports.bound = &pullRequest
	} else if turn.Work.BranchHead != "" {
		// The Turn works on the Work Item's existing branch, so its
		// publications continue it (V5 r2 E5).
		scope.BranchExists, scope.HeadSHA = true, turn.Work.BranchHead
	}
	return turnContext{github: scope}, ports, nil
}

// closedIssue is the Issue that the merge of the Work Item's Pull Request
// closes, if closes, or none.
func closedIssue(workItem integration.WorkItemReference, closes bool) mcpgithub.IssueScope {
	if !closes {
		return mcpgithub.IssueScope{}
	}
	return mcpgithub.IssueScope(workItem.Issue)
}

// turnContext is the capability context of a Turn: its GitHub Scope, whose
// Work Item owns the Turn's collaboration records and whose head is the
// revision its questions are asked against.
type turnContext struct{ github mcpgithub.Scope }

func (context turnContext) CloneCapabilityContext() mcp.CapabilityContext {
	return turnContext{github: context.github.Clone()}
}

func (context turnContext) GitHubScope() mcpgithub.Scope { return context.github.Clone() }

func (context turnContext) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.github.WorkflowID, HeadSHA: context.github.HeadSHA}
}

// turnPorts are the registration-bound ports of one Turn: the core's, and
// the GitHub group's around them. platform is the execution platform's
// capability view of the Turn's ledger, through which the GitHub group reads
// what the execution published, and bound the Pull Request the Turn is
// bound to, if any.
type turnPorts struct {
	integration.TurnPorts
	platform mcp.TurnPorts
	bound    *PullRequest
}

var (
	_ mcpgithub.PublicationReadPorts       = turnPorts{}
	_ mcpgithub.PublishedHeadPorts         = turnPorts{}
	_ mcpgithub.PublicationTipPorts        = turnPorts{}
	_ mcpgithub.SnapshotInstallationPorts  = turnPorts{}
	_ mcpgithub.ReviewHistoryPorts         = turnPorts{}
	_ mcpgithub.ReplaySourcePorts          = turnPorts{}
	_ mcpgithub.ReviewAdmissionPorts       = turnPorts{}
	_ mcpgithub.TurnMutationAdmissionPorts = turnPorts{}
	_ mcpgithub.ConversationPorts          = turnPorts{}
	_ boundPorts                           = turnPorts{}
)

// ListPublicationReads returns the execution's publication evidence from the
// platform; a platform that keeps none serves no publication-bound read.
func (ports turnPorts) ListPublicationReads(ctx context.Context, includeReplays bool) ([]mcpgithub.PublicationRecord, error) {
	reads, ok := ports.platform.(mcpgithub.PublicationReadPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	return reads.ListPublicationReads(ctx, includeReplays)
}

// HasPublishedHead reports from the platform whether Omnigrex published head
// for the Turn's Work Item.
func (ports turnPorts) HasPublishedHead(ctx context.Context, head string) (bool, error) {
	heads, ok := ports.platform.(mcpgithub.PublishedHeadPorts)
	if !ok {
		return false, mcp.ErrToolDependency
	}
	return heads.HasPublishedHead(ctx, head)
}

// WithSnapshotInstallationFence holds the execution's live authority on the
// platform while a default-branch snapshot is installed.
func (ports turnPorts) WithSnapshotInstallationFence(ctx context.Context, key execution.Key, apply func(context.Context) error) error {
	fence, ok := ports.platform.(mcpgithub.SnapshotInstallationPorts)
	if !ok {
		return mcp.ErrToolDependency
	}
	return fence.WithSnapshotInstallationFence(ctx, key, apply)
}

// HasPriorSuccessfulReview reports from the platform whether the Turn
// already submitted a review.
func (ports turnPorts) HasPriorSuccessfulReview(ctx context.Context) (bool, error) {
	history, ok := ports.platform.(mcpgithub.ReviewHistoryPorts)
	if !ok {
		return false, mcp.ErrToolDependency
	}
	return history.HasPriorSuccessfulReview(ctx)
}

// ReplaySource returns the publication record of a reservation that the
// platform's ledger returned to this registration. A platform that keeps no
// publication evidence beyond its reservations (mcp.ReplayReservationPorts),
// such as the memory platform, supplies the reservation alone.
func (ports turnPorts) ReplaySource(id string) (mcpgithub.PublicationRecord, bool) {
	switch sources := ports.platform.(type) {
	case mcpgithub.ReplaySourcePorts:
		return sources.ReplaySource(id)
	case mcp.ReplayReservationPorts:
		reservation, found := sources.ReplayReservation(id)
		return mcpgithub.PublicationRecord{MutationReservation: reservation}, found
	}
	return mcpgithub.PublicationRecord{}, false
}

// AdmitReview asks the core to admit a review that the Turn's agent submits
// under operation, with the text and the Review that RecordNativeReview would
// record under the ID of its reservation.
func (ports turnPorts) AdmitReview(ctx context.Context, operation string, review githubapi.ReviewRequest, pullRequest int64) error {
	return ports.TurnPorts.AdmitReview(ctx, operation, review.Body, submittedReview(review), pullRequest)
}

// RecordNativeReview records a review that the Turn's agent submitted.
func (ports turnPorts) RecordNativeReview(ctx context.Context, operation string, review githubapi.ReviewRequest, pullRequest int64) error {
	return ports.RecordReview(ctx, operation, review.Body, submittedReview(review), pullRequest)
}

// submittedReview records what the agent judged with review. GitHub takes the
// range of an agent's inline comment on one side alone.
func submittedReview(review githubapi.ReviewRequest) repository.Review {
	recorded := repository.Review{Verdict: definition.ReviewApproved, Commit: review.CommitID}
	if review.Event == githubapi.ReviewRequestChanges {
		recorded.Verdict = definition.ReviewChangesRequested
	}
	for _, comment := range review.Comments {
		recorded.Comments = append(recorded.Comments, repository.InlineComment{
			Path: comment.Path, StartLine: cmp.Or(comment.StartLine, comment.Line), Line: comment.Line, Side: string(comment.Side), Text: comment.Body,
		})
	}
	return recorded
}

// RecordProposedPublicationTip records the proposed Git tip of a
// publish_changes reservation through the platform, which binds it to the
// claimed execution's own lease before the push, so recovery can reconcile
// the push; a platform that keeps no publication evidence serves no
// publication.
func (ports turnPorts) RecordProposedPublicationTip(ctx context.Context, mutationID, tip string) error {
	tips, ok := ports.platform.(mcpgithub.PublicationTipPorts)
	if !ok {
		return mcp.ErrToolDependency
	}
	return tips.RecordProposedPublicationTip(ctx, mutationID, tip)
}

// BoundChangeProposal is the reference of the Pull Request the Turn is
// bound to, with the refs its Turn request carries: the association's, or
// those of the GitHub read that adopted it (V5 r4 K1).
func (ports turnPorts) BoundChangeProposal() (PullRequest, bool) {
	if ports.bound == nil {
		return PullRequest{}, false
	}
	return *ports.bound, true
}
