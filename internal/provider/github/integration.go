package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/gitremote"
)

// GitHub is the GitHub API the provider reads and mutates through.
type GitHub interface {
	Reader
	CanDecideWorkItem(ctx context.Context, credential, owner, repository, login string, actorID int64) (bool, error)
	// RepositoryRole is the current repository role of the exact actor, from
	// githubapi.RoleNone to githubapi.RoleAdmin, which the provider
	// resolves as a trigger's permission (Q16).
	RepositoryRole(ctx context.Context, credential, owner, repository, login string, actorID int64) (string, error)
	ListIssueLabels(ctx context.Context, credential, owner, repository string, issue int) ([]githubapi.Label, error)
	AddIssueLabels(ctx context.Context, credential, owner, repository string, issue int, labels []string) ([]githubapi.Label, error)
	RemoveIssueLabel(ctx context.Context, credential, owner, repository string, issue int, label string) error
	ListIssueComments(ctx context.Context, credential, owner, repository string, issue int) ([]githubapi.IssueComment, error)
	CreateIssueComment(ctx context.Context, credential, owner, repository string, issue int, comment githubapi.CommentRequest) (githubapi.IssueComment, error)
	// UpdateIssueBody replaces the body of an Issue with the body and the
	// marker of description (M6-Q4).
	UpdateIssueBody(ctx context.Context, credential, owner, repository string, issue int, description githubapi.CommentRequest) (githubapi.Issue, error)
	// UpdateIssue writes the title, description, and state of a Work Item to
	// its Linked Issue (WriteIssue).
	UpdateIssue(ctx context.Context, credential, owner, repository string, issue int, update githubapi.IssueUpdate) (githubapi.Issue, error)
	// CreateIssue and VisitNewestIssues create an Issue and find the one that
	// an earlier try created (createdIssue).
	CreateIssue(ctx context.Context, credential, owner, repository string, issue githubapi.CreateIssueRequest) (githubapi.Issue, error)
	VisitNewestIssues(ctx context.Context, credential, owner, repository string, visit func(githubapi.Issue) bool) error
	// AddSubIssue adds the Issue of ID subIssue as a sub-issue of the Issue
	// number, which shows a Work Item under the one it was created from
	// (M7-Q64), and HasSubIssue reports whether it is one.
	AddSubIssue(ctx context.Context, credential, owner, repository string, number int, subIssue int64) error
	HasSubIssue(ctx context.Context, credential, owner, repository string, number int, subIssue int64) (bool, error)
	// MergePullRequest and DeleteBranch merge a Change Proposal at its
	// approved head and delete its head branch (M7-Q26).
	MergePullRequest(ctx context.Context, credential, owner, repository string, pullRequest int, head, method string) (string, error)
	DeleteBranch(ctx context.Context, credential, owner, repository, branch string) error
	// CommitsBehind counts the commits of the head of the branch base that
	// the commit head lacks, which a merge Stage reads before it merges.
	CommitsBehind(ctx context.Context, credential, owner, repository, base, head string) (int, error)
	// CreateFileCommit, CreateBranch, UpdateBranch, and OpenSidePullRequest
	// write an Omnigrex-held plan onto the branch of a repository_publish
	// Stage and open its Side Pull Request, which closes no Issue: the
	// commit first, which no branch reaches until the branch is created at
	// it or moved to it without force (M7-Q43, Q54).
	CreateFileCommit(ctx context.Context, credential, owner, repository string, file githubapi.CommitFileRequest) (string, error)
	CreateBranch(ctx context.Context, credential, owner, repository, branch, sha string) error
	UpdateBranch(ctx context.Context, credential, owner, repository, branch, sha string) error
	OpenSidePullRequest(ctx context.Context, credential, owner, repository string, pullRequest githubapi.SidePullRequestRequest) (githubapi.PullRequest, error)
}

// Reader is the part of GitHub that the provider reads for the core
// (Reads, Evaluate, IngestReview, and Repository): the repository content of
// the Definitions and Agent Profiles, the checks, the Issue state, the Change
// Proposal, branch, and review reads, and the default branch a Turn starts
// from.
type Reader interface {
	CIObserver
	ResolveDefaultBranchCommit(ctx context.Context, credential, owner, repository string) (string, error)
	ListRepositoryDirectoryFiles(ctx context.Context, credential, owner, repository, directory, commitSHA string) ([]string, error)
	FetchRepositoryFile(ctx context.Context, credential, owner, repository, path, commitSHA string) ([]byte, error)
	ResolveDefaultBranch(ctx context.Context, credential, owner, repository string) (githubapi.DefaultBranch, error)
	// ListBranchActivity is the activity of a branch newest first, back to
	// its newest change at or before since, which tells the head of the
	// default branch when a github_checks activation on it started
	// (M7-Q66).
	ListBranchActivity(ctx context.Context, credential, owner, repository string, repositoryID int64, branch string, since time.Time) ([]githubapi.BranchActivity, error)
	// ResolveBranchHead is the head commit of a branch; a branch that does
	// not exist is a 404 APIError.
	ResolveBranchHead(ctx context.Context, credential, owner, repository, branch string) (string, error)
	GetIssue(ctx context.Context, credential, owner, repository string, issue int) (githubapi.Issue, error)
	ListPullRequests(ctx context.Context, credential, owner, repository string, input githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error)
	GetPullRequest(ctx context.Context, credential, owner, repository string, pullRequest int) (githubapi.PullRequest, error)
	// GetPullRequestReview and ListPullRequestReviewComments read a review
	// that its webhook delivered, with its inline comments, for the record of
	// it (UI-Q25).
	GetPullRequestReview(ctx context.Context, credential, owner, repository string, pullRequest int, review int64) (githubapi.Review, error)
	ListPullRequestReviewComments(ctx context.Context, credential, owner, repository string, pullRequest int, review int64) ([]githubapi.ReviewComment, error)
}

// CIObserver reads the CI of a Change Proposal's head (Q10) or of the
// default branch's head (M7-Q66), whose check suites a checks: all
// selection waits for (M7-Q75).
type CIObserver interface {
	DiscoverRequiredCI(ctx context.Context, credential, owner, repository string, repositoryID int64, branch string) githubapi.CIInventory
	ObserveCI(ctx context.Context, credential, owner, repository, head string, repositoryID int64) githubapi.CIObservation
	GetCheckSuites(ctx context.Context, credential, owner, repository string, repositoryID int64, head string) ([]githubapi.CheckSuite, error)
	VerifyCITarget(ctx context.Context, credential, owner, repository string, repositoryID, pullRequestID int64, number int, head, headRef, baseRef string) githubapi.CITargetMapping
}

// Deliveries is the webhook inbox as the provider's intake completes it.
type Deliveries interface {
	// CompleteDelivery durably completes a claimed delivery, fenced by its
	// claim token, once the core has applied its event.
	CompleteDelivery(ctx context.Context, deliveryID, claimToken string) error
}

// Config holds what the GitHub provider owns.
type Config struct {
	GitHub GitHub
	// Credential returns the Developer App's installation credential for the
	// repository owner/repository, which reaches only the one with
	// repositoryID.
	Credential func(ctx context.Context, owner, repository string, repositoryID int64) (string, error)
	// Installed lists the repositories that the Developer App is installed on,
	// over all its installations.
	Installed func(ctx context.Context) (githubapi.InstalledRepositories, error)
	// Apps returns the bot logins of Omnigrex's own GitHub Apps, in no
	// particular order. Their events never trigger (Q16). They are
	// required: GitHub may report an App as a collaborator with write
	// permission, so these logins alone keep Omnigrex's own events from
	// triggering. They are resolved when needed, since only GitHub knows an
	// App's login; no trigger is delivered without them.
	Apps func(ctx context.Context) ([]string, error)
	// DeveloperLogin returns the Developer App's bot login: only its
	// comments are Omnigrex's own (Q14). It is required and resolved from the
	// App's own identity, never from the order of Apps; no comment is
	// deduplicated without it.
	DeveloperLogin func(ctx context.Context) (string, error)
	// Deliveries is the webhook inbox the intake completes.
	Deliveries Deliveries
	// RemoteBase is the Git remote of the repositories a Turn clones and
	// publishes to.
	RemoteBase gitremote.BaseURL
	// UIAddress is the address of the Omnigrex UI, which what is mirrored to
	// an Issue links to, or "" for no links (UI-Q43).
	UIAddress string
	// CollaborationOff turns GitHub collaboration off (UI-Q13): the
	// intake takes nothing up from an Issue, its comments, or its labels but
	// whether it is closed, which the core only records.
	CollaborationOff bool
}

// Integration is the GitHub provider composed for the coordinator core: an
// integration.Provider, whose Intake delivers the webhook events to the
// core.
type Integration struct {
	config   Config
	contents contentCache
}

var _ integration.Provider = (*Integration)(nil)

// New validates config and returns the provider.
func New(config Config) (*Integration, error) {
	switch {
	case config.GitHub == nil || config.Credential == nil:
		return nil, errors.New("github provider: GitHub and its credential are required")
	case config.Installed == nil:
		return nil, errors.New("github provider: the list of the installed repositories is required")
	case config.Apps == nil:
		return nil, errors.New("github provider: the bot logins of the Omnigrex Apps are required")
	case config.DeveloperLogin == nil:
		return nil, errors.New("github provider: the bot login of the Developer App is required")
	case config.Deliveries == nil:
		return nil, errors.New("github provider: the webhook deliveries are required")
	case config.RemoteBase.String() == "":
		return nil, errors.New("github provider: the Git remote base is required")
	}
	return &Integration{config: config}, nil
}

// DefinitionProvider implements integration.Provider: the provider as the
// Definition loader validates Definitions for it (Provider).
func (provider *Integration) DefinitionProvider() definition.Provider { return Provider() }

// InstalledRepositories implements integration.Provider: the repositories in
// the installations of the Developer App. An installation serves the repositories
// of one account, so those of an account whose installation fails stay.
func (provider *Integration) InstalledRepositories(ctx context.Context, last []Repository) (integration.InstalledRepositories, error) {
	installed, err := provider.config.Installed(ctx)
	if err != nil {
		return integration.InstalledRepositories{}, explained(err)
	}
	var found integration.InstalledRepositories
	for _, listed := range installed.Repositories {
		found.Repositories = append(found.Repositories, Repository(listed))
	}
	for _, unread := range installed.Unread {
		found.Unread = append(found.Unread, integration.UnreadRepositories{Owner: unread.Account, Err: explained(unread.Err)})
		for _, stored := range last {
			if strings.EqualFold(stored.Owner, unread.Account) && !slices.ContainsFunc(found.Repositories, func(listed Repository) bool { return listed.ID == stored.ID }) {
				found.Repositories = append(found.Repositories, stored)
			}
		}
	}
	return found, nil
}

// notInstalled is a failure that is integration.ErrNotInstalled, with the text and the
// diagnostics of what GitHub answered.
type notInstalled struct{ error }

func (failure notInstalled) Unwrap() error { return failure.error }

func (notInstalled) Is(target error) bool { return target == integration.ErrNotInstalled }

// credential returns the Developer App's credential of a repository. For one that the
// App is not installed on, GitHub finds no installation, or refuses a token of the
// installation that reaches it (integration.ErrNotInstalled).
func (provider *Integration) credential(ctx context.Context, repository Repository) (string, error) {
	credential, err := provider.config.Credential(ctx, repository.Owner, repository.Name, repository.ID)
	if err != nil {
		if status := githubapi.SafeFailureDiagnostics(err).HTTPStatus; status == http.StatusNotFound || status == http.StatusUnprocessableEntity {
			err = notInstalled{err}
		}
		return "", fmt.Errorf("acquire the Developer App credential of %s/%s: %w", repository.Owner, repository.Name, err)
	}
	return credential, nil
}

// deliveryCredential returns the Developer App's credential of a repository
// for the trigger of a delivery while the core applies it: one credential,
// resolved when it is first needed, serves the whole delivery, as one did
// before the provider boundary. Outside its delivery, such as for an effect,
// a credential is resolved as credential does.
func (provider *Integration) deliveryCredential(ctx context.Context, delivery string, repository Repository) (string, error) {
	scoped := scopeOf(ctx, delivery)
	if scoped == nil || scoped.repository.ID != repository.ID {
		return provider.credential(ctx, repository)
	}
	scoped.mutex.Lock()
	defer scoped.mutex.Unlock()
	if scoped.credential == "" {
		credential, err := provider.credential(ctx, repository)
		if err != nil {
			return "", err
		}
		scoped.credential = credential
	}
	return scoped.credential, nil
}

// deliveryScope is what the provider knows of the delivery whose event the
// intake applies: the event's repository, as GitHub names it now, the label
// the event added, if any, and the Developer App's credential of the
// repository once it is resolved.
type deliveryScope struct {
	delivery   string
	repository Repository
	label      string
	// pullRequest is the number of the Pull Request that the label was
	// added to, or 0 for a label added to the Issue.
	pullRequest int64

	mutex      sync.Mutex
	credential string
}

type deliveryKey struct{}

// withDelivery scopes ctx to the delivery of an event on a repository that
// added label, or "", to the Issue, or to the Pull Request of number
// pullRequest if not 0.
func withDelivery(ctx context.Context, delivery string, repository Repository, label string, pullRequest int64) context.Context {
	return context.WithValue(ctx, deliveryKey{}, &deliveryScope{delivery: delivery, repository: repository, label: label, pullRequest: pullRequest})
}

// scopeOf returns the scope of delivery in ctx, or nil outside it.
func scopeOf(ctx context.Context, delivery string) *deliveryScope {
	scoped, _ := ctx.Value(deliveryKey{}).(*deliveryScope)
	if scoped == nil || delivery == "" || scoped.delivery != delivery {
		return nil
	}
	return scoped
}

// deliveredLabel is the label that the event of delivery added, or "", and
// the number of the Pull Request it was added to, or 0 for the Issue.
func deliveredLabel(ctx context.Context, delivery string) (string, int64) {
	if scoped := scopeOf(ctx, delivery); scoped != nil {
		return scoped.label, scoped.pullRequest
	}
	return "", 0
}

// developerLogin resolves the Developer App's bot login.
func (provider *Integration) developerLogin(ctx context.Context) (string, error) {
	return appLogin(ctx, "Developer", provider.config.DeveloperLogin)
}

// apps resolves the bot logins of the Omnigrex Apps. No login, or a blank
// one, names no App, so it fails closed.
func (provider *Integration) apps(ctx context.Context) ([]string, error) {
	logins, err := provider.config.Apps(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve the bot logins of the Omnigrex Apps: %w", err)
	}
	if len(logins) == 0 || slices.ContainsFunc(logins, func(login string) bool { return strings.TrimSpace(login) == "" }) {
		return nil, fmt.Errorf("the bot logins of the Omnigrex Apps %q are incomplete", logins)
	}
	trimmed := make([]string, 0, len(logins))
	for _, login := range logins {
		trimmed = append(trimmed, strings.TrimSpace(login))
	}
	return trimmed, nil
}

// appLogin resolves one App's bot login. A blank login names no App, so it
// fails closed.
func appLogin(ctx context.Context, app string, resolve func(context.Context) (string, error)) (string, error) {
	login, err := resolve(ctx)
	if err != nil {
		return "", fmt.Errorf("resolve the bot login of the %s App: %w", app, err)
	}
	if login = strings.TrimSpace(login); login == "" {
		return "", fmt.Errorf("the bot login of the %s App is blank", app)
	}
	return login, nil
}

// NotFound reports a GitHub API error of a resource that does not exist.
func NotFound(err error) bool {
	var apiError *githubapi.APIError
	return errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound
}
