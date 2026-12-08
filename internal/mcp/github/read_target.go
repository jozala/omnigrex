package github

import (
	"fmt"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
)

// publicationReadTarget is derived observation context, never token authority or
// mutation fencing. Only the GitHub-path capability can attach it to an Invocation.
type publicationReadTarget struct {
	HeadSHA     string
	PullRequest *PullRequestScope
}

func publicationBoundRead(name string) bool {
	switch name {
	case mcp.ToolGetPullRequest, mcp.ToolGetHandoff, mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads,
		mcp.ToolGetCheckRuns, mcp.ToolGetCheckRunDiagnostics, mcp.ToolListCIRuns, mcp.ToolGetCIRun,
		mcp.ToolGetCIJobLogs, mcp.ToolSearchCIJobLogs:
		return true
	default:
		return false
	}
}

// resolvePublicationRead uses only the exact live Turn/epoch ledger, including
// acknowledged ancestor replays. It deliberately does not consult GitHub's
// current branch tip or the process-local mutation planning maps.
func (provider *Provider) resolvePublicationRead(scope TurnScope, mutations []PublicationRecord) (publicationReadTarget, error) {
	target := publicationReadTarget{HeadSHA: scope.HeadSHA, PullRequest: scope.Clone().PullRequest}
	if scope.Role != role.Developer {
		return target, nil
	}
	var previous int64
	for _, mutation := range mutations {
		if mutation.Provenance.AgentTurnID != scope.AgentTurnID || mutation.Provenance.ExecutionEpoch != scope.ExecutionEpoch ||
			mutation.State != mcp.MutationSucceeded || mutation.ID == "" || mutation.InvocationNumber <= previous {
			return publicationReadTarget{}, mcp.ErrToolPrecondition
		}
		previous = mutation.InvocationNumber
		metadata := replayMetadataForScope(mutation.ToolName, scope)
		if mutation.Metadata.ExternalService != metadata.ExternalService || mutation.Metadata.ExternalResourceID != metadata.ExternalResourceID || !validRevision(mutation.Metadata.ExpectedSHA) {
			return publicationReadTarget{}, mcp.ErrToolPrecondition
		}
		switch mutation.ToolName {
		case mcp.ToolPublishChanges:
			var result struct {
				Head    string `json:"head"`
				Branch  string `json:"branch"`
				Changed *bool  `json:"changed"`
			}
			if !decodeExactResult(mutation.Result, &result) || result.Changed == nil || !validRevision(result.Head) || result.Branch != scope.Branch ||
				mutation.HistoryPublication && *result.Changed && mutation.ProposedSHA == "" ||
				mutation.ProposedSHA != "" && (!*result.Changed || mutation.ProposedSHA != result.Head) ||
				*result.Changed && result.Head == mutation.Metadata.ExpectedSHA || !*result.Changed && result.Head != mutation.Metadata.ExpectedSHA {
				return publicationReadTarget{}, mcp.ErrToolPrecondition
			}
			// Historical replay may start and finish behind a repaired retry head.
			// It is still fully validated above, but only a publication connected to
			// the current target may advance it. Other valid rows cannot grant a
			// different head, roll the target back, or disable its existing reads.
			if mutation.Metadata.ExpectedSHA == target.HeadSHA {
				target.HeadSHA = result.Head
			}
		case mcp.ToolOpenPR:
			pr, _, ok := restoredPullRequest(mutation.Result, target.HeadSHA, scope)
			if !ok || mutation.Metadata.ExpectedSHA != target.HeadSHA || !sameOrMissingPullRequest(target.PullRequest, pr) {
				return publicationReadTarget{}, mcp.ErrToolPrecondition
			}
			target.PullRequest = pr
		default:
			return publicationReadTarget{}, fmt.Errorf("%w: non-publication read evidence", mcp.ErrToolPrecondition)
		}
	}
	return target, nil
}

// Absence applies only to observation tools, never PR mutations or errors.
func prScopedRead(name string) bool {
	switch name {
	case mcp.ToolGetPullRequest, mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetHandoff:
		return true
	default:
		return false
	}
}
