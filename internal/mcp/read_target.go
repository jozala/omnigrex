package mcp

import (
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// publicationReadTarget is derived observation context, never token authority or
// mutation fencing. Only the GitHub-path capability can attach it to an Invocation.
type publicationReadTarget struct {
	HeadSHA     string
	PullRequest *PullRequestScope
}

func publicationBoundRead(name string) bool {
	switch name {
	case ToolGetPullRequest, ToolGetHandoff, ToolListPullRequestReviews, ToolListReviewThreads,
		ToolGetCheckRuns, ToolGetCheckRunDiagnostics, ToolListCIRuns, ToolGetCIRun,
		ToolGetCIJobLogs, ToolSearchCIJobLogs:
		return true
	default:
		return false
	}
}

// resolvePublicationRead uses only the exact live Turn/epoch ledger, including
// acknowledged ancestor replays. It deliberately does not consult GitHub's
// current branch tip or the process-local mutation planning maps.
func (backend *ProductionBackend) resolvePublicationRead(scope ToolScope, mutations []store.MutationReservation) (publicationReadTarget, error) {
	target := publicationReadTarget{HeadSHA: scope.HeadSHA, PullRequest: cloneToolScope(scope).PullRequest}
	if scope.Role != role.Developer {
		return target, nil
	}
	var previous int64
	for _, mutation := range mutations {
		if mutation.AgentTurnID != scope.AgentTurnID || mutation.ExecutionEpoch != scope.ExecutionEpoch ||
			mutation.State != store.MutationSucceeded || mutation.ID == "" || mutation.InvocationNumber <= previous {
			return publicationReadTarget{}, ErrToolPrecondition
		}
		previous = mutation.InvocationNumber
		metadata := replayMetadataForScope(mutation.ToolName, scope)
		if mutation.ExternalService != metadata.ExternalService || mutation.ExternalResourceID != metadata.ExternalResourceID || !validRevision(mutation.ExpectedSHA) {
			return publicationReadTarget{}, ErrToolPrecondition
		}
		switch mutation.ToolName {
		case ToolPublishChanges:
			var result struct {
				Head    string `json:"head"`
				Branch  string `json:"branch"`
				Changed *bool  `json:"changed"`
			}
			if !decodeExactResult(mutation.Result, &result) || result.Changed == nil || !validRevision(result.Head) || result.Branch != scope.Branch ||
				mutation.HistoryPublication && *result.Changed && mutation.ProposedSHA == "" ||
				mutation.ProposedSHA != "" && (!*result.Changed || mutation.ProposedSHA != result.Head) ||
				*result.Changed && result.Head == mutation.ExpectedSHA || !*result.Changed && result.Head != mutation.ExpectedSHA {
				return publicationReadTarget{}, ErrToolPrecondition
			}
			// Historical replay may start and finish behind a repaired retry head.
			// It is still fully validated above, but only a publication connected to
			// the current target may advance it. Other valid rows cannot grant a
			// different head, roll the target back, or disable its existing reads.
			if mutation.ExpectedSHA == target.HeadSHA {
				target.HeadSHA = result.Head
			}
		case ToolOpenPR:
			pr, _, ok := restoredPullRequest(mutation.Result, target.HeadSHA, scope)
			if !ok || mutation.ExpectedSHA != target.HeadSHA || !sameOrMissingPullRequest(target.PullRequest, pr) {
				return publicationReadTarget{}, ErrToolPrecondition
			}
			target.PullRequest = pr
		default:
			return publicationReadTarget{}, fmt.Errorf("%w: non-publication read evidence", ErrToolPrecondition)
		}
	}
	return target, nil
}

type publicationReadResolver interface {
	resolvePublicationRead(ToolScope, []store.MutationReservation) (publicationReadTarget, error)
}

// Absence applies only to observation tools, never PR mutations or errors.
func prScopedRead(name string) bool {
	switch name {
	case ToolGetPullRequest, ToolListPullRequestReviews, ToolListReviewThreads, ToolGetHandoff:
		return true
	default:
		return false
	}
}
