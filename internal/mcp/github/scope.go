package github

import (
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
)

// RepositoryScope is the GitHub repository of one Turn.
type RepositoryScope struct {
	ID    int64  `json:"id"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// IssueScope is the GitHub Issue that the merge of a Turn's Pull Request
// closes: the Linked Issue of its Work Item, or the zero IssueScope for a Work
// Item without one or a Workflow that keeps it open after the merge.
type IssueScope struct {
	ID     int64 `json:"id"`
	Number int64 `json:"number"`
}

// PullRequestScope is the GitHub Pull Request of one Turn's Change Proposal.
type PullRequestScope struct {
	ID     int64 `json:"id"`
	Number int64 `json:"number"`
}

// Scope is the GitHub capability context of one Turn. The registering binding
// validates it; the provider validates its GitHub relationships again on every
// call. An absent PullRequest never grants access to any Pull Request, and
// HeadSHA is the pinned starting head, never a mutable branch tip.
//
// WorkflowID, Role, AgentProfileName, and RoleDisplayName are the Work Item
// correlation and Role identity that markers, credential selection, and
// signatures use.
type Scope struct {
	WorkflowID       string
	Role             role.ID
	AgentProfileName string
	RoleDisplayName  string
	Repository       RepositoryScope
	// WorkItem is the reference of the Work Item, such as W-12, by which
	// its Pull Request names it.
	WorkItem string
	// Issue is the Issue that the merge of the Pull Request closes, and
	// OpenIssue the Linked Issue that stays open after it; at most one is set.
	Issue, OpenIssue     IssueScope
	PullRequest          *PullRequestScope
	Branch               string
	BranchExists         bool
	RecoveredPublication bool
	DefaultBranch        string
	HeadSHA              string
	TurnCreatedAt        time.Time
}

// Clone returns a copy that shares no mutable state with scope.
func (scope Scope) Clone() Scope {
	if scope.PullRequest != nil {
		pullRequest := *scope.PullRequest
		scope.PullRequest = &pullRequest
	}
	return scope
}

// CloneCapabilityContext lets a GitHub-only composition bind Scope directly.
func (scope Scope) CloneCapabilityContext() mcp.CapabilityContext { return scope.Clone() }

// GitHubScope implements ScopeSource.
func (scope Scope) GitHubScope() Scope { return scope.Clone() }

// valid reports whether the scope is an Issue or none.
func (issue IssueScope) valid() bool {
	return issue == IssueScope{} || issue.ID > 0 && issue.Number > 0 && issue.Number <= int64(^uint(0)>>1)
}

// ScopeSource is implemented by a capability context that carries a GitHub
// Scope.
type ScopeSource interface {
	GitHubScope() Scope
}

// TurnScope is one invocation's execution identity with its GitHub Scope.
type TurnScope struct {
	mcp.ToolScope
	Scope
}

// TurnScopeOf returns the execution identity and GitHub Scope of scope. A
// capability context without a GitHub Scope yields the zero Scope, which the
// provider's invocation validation rejects before any GitHub access.
func TurnScopeOf(scope mcp.ToolScope) TurnScope {
	turn := TurnScope{ToolScope: scope}
	if source, ok := scope.Context.(ScopeSource); ok {
		turn.Scope = source.GitHubScope()
	}
	return turn
}

// Clone returns a copy that shares no mutable state with scope.
func (scope TurnScope) Clone() TurnScope {
	return TurnScope{ToolScope: scope.ToolScope.Clone(), Scope: scope.Scope.Clone()}
}
