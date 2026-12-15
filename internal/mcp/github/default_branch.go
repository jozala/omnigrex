package github

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/gitdelivery"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

type SnapshotAcquirer interface {
	AcquireSnapshot(context.Context, string, string, string, string) (gitdelivery.Snapshot, error)
}
type defaultBranchResolver interface {
	GetRepository(context.Context, string, string, string) (githubapi.InstallationRepository, error)
	ResolveDefaultBranch(context.Context, string, string, string) (githubapi.DefaultBranch, error)
}

type defaultBranchResult struct {
	Reason         string          `json:"reason,omitempty"`
	Status         string          `json:"status"`
	Repository     RepositoryScope `json:"repository"`
	Branch         string          `json:"branch"`
	SHA            string          `json:"sha,omitempty"`
	Ref            string          `json:"ref,omitempty"`
	ObservedAt     time.Time       `json:"observed_at"`
	ReobservedAt   *time.Time      `json:"reobserved_at,omitempty"`
	ObservedBranch string          `json:"observed_branch,omitempty"`
	ObservedSHA    string          `json:"observed_sha,omitempty"`
}

func (provider *Provider) refreshDefaultBranch(ctx context.Context, invocation mcp.Invocation, installFence func(context.Context, func(context.Context) error) error) (json.RawMessage, error) {
	resolver, ok := provider.github.(defaultBranchResolver)
	if !ok || provider.snapshots == nil || provider.installer == nil || installFence == nil {
		return nil, mcp.ErrToolDependency
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	scope := TurnScopeOf(invocation.Scope)
	result := defaultBranchResult{Status: "unavailable", Repository: scope.Repository, Branch: scope.DefaultBranch, ObservedAt: time.Now().UTC()}
	finish := func() (json.RawMessage, error) { return json.Marshal(result) }
	credential, err := provider.credential(ctx, invocation.Name, scope.Role, scope.Repository)
	if err != nil {
		result.Reason = "credential_unavailable"
		return finish()
	}
	repository, err := resolver.GetRepository(ctx, credential, scope.Repository.Owner, scope.Repository.Name)
	if err != nil {
		result.Reason = "repository_unavailable"
		return finish()
	}
	if repository.ID != scope.Repository.ID || !strings.EqualFold(repository.Owner, scope.Repository.Owner) || !strings.EqualFold(repository.Name, scope.Repository.Name) {
		result.Reason = "repository_changed"
		return finish()
	}
	first, err := resolver.ResolveDefaultBranch(ctx, credential, scope.Repository.Owner, scope.Repository.Name)
	result.ObservedAt = time.Now().UTC()
	if err != nil || !validRevision(first.CommitSHA) || !ValidBranchResourceName(first.Name) {
		result.Reason = "observation_unavailable"
		return finish()
	}
	result.ObservedBranch = first.Name
	result.ObservedSHA = first.CommitSHA
	if first.Name != scope.DefaultBranch {
		result.Status = "default_branch_changed"
		return finish()
	}
	remote, err := provider.remoteBase.RepositoryURL(scope.Repository.Owner, scope.Repository.Name)
	if err != nil {
		return finish()
	}
	// The gateway's durable mutation UUID and exact execution identity make this
	// namespace independent of agent arguments and of existing workspace refs.
	identity := sha256.Sum256([]byte(invocation.Mutation.ExternalResourceID + ":" + invocation.OperationID))
	ref := "refs/omnigrex/default/" + hex.EncodeToString(identity[:])
	snapshot, err := provider.snapshots.AcquireSnapshot(ctx, remote, credential, first.CommitSHA, ref)
	if err != nil {
		result.Reason = "acquisition_unavailable"
		return finish()
	}
	if snapshot.SHA != first.CommitSHA || snapshot.Ref != ref {
		return nil, mcp.ErrToolPrecondition
	}
	key := snapshotExecutionKey(scope.ToolScope)
	installCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	err = provider.installer.InstallSnapshot(installCtx, execution.WorkspaceRef{Key: key}, snapshot, installFence)
	// Installation/resumption errors may leave additive bytes behind. They never
	// become usable success evidence, even if the reference happens to exist.
	if err != nil {
		if errors.Is(err, execution.ErrAuthorityLost) || errors.Is(err, execution.ErrUnknownEffect) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, mcp.OutcomeUnknown(err)
		}
		result.Reason = "workspace_rejected"
		return finish()
	}
	result.SHA = snapshot.SHA
	result.Ref = snapshot.Ref
	second, err := resolver.ResolveDefaultBranch(ctx, credential, scope.Repository.Owner, scope.Repository.Name)
	now := time.Now().UTC()
	result.ReobservedAt = &now
	if err != nil || !validRevision(second.CommitSHA) || !ValidBranchResourceName(second.Name) {
		result.Reason = "reobservation_unavailable"
		return finish()
	}
	repository, err = resolver.GetRepository(ctx, credential, scope.Repository.Owner, scope.Repository.Name)
	if err != nil || repository.ID != scope.Repository.ID || !strings.EqualFold(repository.Owner, scope.Repository.Owner) || !strings.EqualFold(repository.Name, scope.Repository.Name) {
		result.Reason = "repository_changed"
		return finish()
	}
	result.ObservedBranch = second.Name
	result.ObservedSHA = second.CommitSHA
	switch {
	case second.Name != scope.DefaultBranch:
		result.Status = "default_branch_changed"
	case second.CommitSHA != first.CommitSHA:
		result.Status = "stale"
	default:
		result.Status = "current"
	}
	if result.Status != "default_branch_changed" {
		provider.recordRefreshedDefaultBranch(scope, result.SHA)
	}
	return finish()
}

// recordRefreshedDefaultBranch remembers the default-branch commit that a
// refresh installed in the Turn's workspace, the latest one of the Turn.
func (provider *Provider) recordRefreshedDefaultBranch(scope TurnScope, sha string) {
	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	provider.refreshedHeads[publicationTurnKey(scope)] = sha
}

// RefreshedDefaultBranch is the default-branch commit that the latest
// refresh_default_branch of this Turn installed in its workspace, current
// or stale, or "" when it installed none, such as the commit a plan
// revision records as investigated (M6-Q6).
func (provider *Provider) RefreshedDefaultBranch(scope mcp.ToolScope) string {
	provider.publicationMutex.Lock()
	defer provider.publicationMutex.Unlock()
	return provider.refreshedHeads[publicationTurnKey(TurnScopeOf(scope))]
}

func snapshotExecutionKey(scope mcp.ToolScope) execution.Key {
	return execution.Key{AssignmentID: scope.AgentParticipantID, AgentSessionID: scope.AgentSessionID, AgentTurnID: scope.AgentTurnID, ExecutionEpoch: scope.ExecutionEpoch, RuntimeProfileName: scope.RuntimeProfileName, RuntimeProfileVersion: scope.RuntimeProfileVersion}
}

// A completed local observation has no external artifact to rediscover. Validate
// its durable, exact-epoch receipt without touching the stopped workspace or
// creating a new observation. This proves historical completion, not freshness.
func reconcileSucceededDefaultBranch(scope reconciliationScope, mutation recoveredMutation) (mcp.MutationReconciliation, error) {
	resource := fmt.Sprintf("%d:%s:%s:%s:%d", scope.Repository.ID, scope.Turn.AgentParticipantID, scope.Turn.AgentSessionID, scope.Turn.ID, scope.Turn.ExecutionEpoch)
	var result defaultBranchResult
	if scope.Turn.AgentSessionID == "" || mutation.ExternalService != "workspace" || mutation.ExternalResourceID != resource ||
		!decodePersistedRequest(mutation.Result, &result) || result.Repository.ID != scope.Repository.ID ||
		!strings.EqualFold(result.Repository.Owner, scope.Repository.Owner) || !strings.EqualFold(result.Repository.Name, scope.Repository.Name) ||
		!ValidBranchResourceName(result.Branch) || result.ObservedAt.IsZero() ||
		result.ReobservedAt != nil && result.ReobservedAt.Before(result.ObservedAt) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	identity := sha256.Sum256([]byte(resource + ":" + mutation.ID))
	installed := result.SHA != "" || result.Ref != ""
	if installed && (!validRevision(result.SHA) || result.Ref != "refs/omnigrex/default/"+hex.EncodeToString(identity[:])) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	switch result.Status {
	case "current", "stale":
		if !installed || result.ReobservedAt == nil || result.ObservedBranch != result.Branch || !validRevision(result.ObservedSHA) ||
			(result.Status == "current") != (result.ObservedSHA == result.SHA) || result.Reason != "" {
			return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
		}
	case "default_branch_changed":
		if !ValidBranchResourceName(result.ObservedBranch) || result.ObservedBranch == result.Branch || !validRevision(result.ObservedSHA) || installed && result.ReobservedAt == nil {
			return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
		}
	case "unavailable":
		if result.Reason == "" {
			return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
		}
	default:
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	return foundReconciliation(mutation.Result), nil
}
