// Package coordinator is the configurable Workflow coordinator (phase-two
// plan sections 3 and 6.4): it binds a Work Item to a repository-owned
// Workflow by the binding label omnigrex:workflow:<name> (Q9, Q16), starts
// an Attempt on the Workflow's Definition snapshot (Q8), activates the Stage
// of the built-in workflow.started event (Q11), runs each agent Stage as one
// Turn of its Participant on the Turn execution platform (Q19, Q22), records
// the outcome the Turn declares through complete_stage (Q5), chains Stages
// through the events that outcome and hook actions emit (Q4), runs the
// GitHub actions as ordered durable effect jobs (Q14), and projects the
// Stage status labels and COMPLETED on the Issue level-based (Q19, Q28).
//
// The coordinator acts only through its ports: it receives normalized webhook
// events as the platform's webhook.Coordinator and completes their
// deliveries, and it uses the Work Item and snapshot repositories, GitHub
// with the Developer App's credential and, for review evidence, the Reviewer
// App's, the execution platform's Turn requests
// and result deliveries, the MCP gateway, and the Agent Session provisioning
// of the platform binding.
package coordinator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	// ResultRoute is the coordinator's result route: composition registers
	// it with the execution platform, which admits the coordinator's Turn
	// requests on it and delivers their results to ConsumeResult.
	ResultRoute turnexecution.ResultRoute = "CONFIGURABLE_COORDINATOR"
	// OwnerKind is the platform owner kind of the coordinator's Work
	// Items: the platform owner of every Participant's Agent Session is its
	// Work Item, whose ID is the owner ID (decision D-OWN), so the
	// platform's owner-scoped invariants hold per Work Item.
	OwnerKind = "coordinator"
	// resultLease is the delivery lease of one result consumption.
	resultLease = time.Minute
	// resultRetryDelay delays a released result consumption.
	resultRetryDelay = 30 * time.Second
	// staleRetries bounds the optimistic retries of one aggregate change.
	staleRetries = 3
)

// GitHub is the GitHub API the coordinator reads and mutates through.
type GitHub interface {
	definition.Source
	CIObserver
	ResolveDefaultBranch(ctx context.Context, credential, owner, repository string) (githubapi.DefaultBranch, error)
	// ResolveBranchHead is the head commit of a branch; a branch that does
	// not exist is a 404 APIError.
	ResolveBranchHead(ctx context.Context, credential, owner, repository, branch string) (string, error)
	CanDecideWorkItem(ctx context.Context, credential, owner, repository, login string, actorID int64) (bool, error)
	// RepositoryRole is the current repository role of the exact actor, from
	// githubapi.RoleNone to githubapi.RoleAdmin, which the actor policy of
	// a human trigger checks (Q16).
	RepositoryRole(ctx context.Context, credential, owner, repository, login string, actorID int64) (string, error)
	GetIssue(ctx context.Context, credential, owner, repository string, issue int) (githubapi.Issue, error)
	ListPullRequests(ctx context.Context, credential, owner, repository string, input githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error)
	ListIssueLabels(ctx context.Context, credential, owner, repository string, issue int) ([]githubapi.Label, error)
	AddIssueLabels(ctx context.Context, credential, owner, repository string, issue int, labels []string) ([]githubapi.Label, error)
	RemoveIssueLabel(ctx context.Context, credential, owner, repository string, issue int, label string) error
	ListIssueComments(ctx context.Context, credential, owner, repository string, issue int) ([]githubapi.IssueComment, error)
	CreateIssueComment(ctx context.Context, credential, owner, repository string, issue int, comment githubapi.CommentRequest) (githubapi.IssueComment, error)
	GetPullRequest(ctx context.Context, credential, owner, repository string, pullRequest int) (githubapi.PullRequest, error)
	ListPullRequestReviews(ctx context.Context, credential, owner, repository string, pullRequest int) ([]githubapi.Review, error)
}

// Deliveries is the webhook inbox as the coordinator completes it.
type Deliveries interface {
	// CompleteDelivery durably completes a claimed delivery, fenced by its
	// claim token, once the coordinator has applied its event.
	CompleteDelivery(ctx context.Context, deliveryID, claimToken string) error
}

// Sessions provisions the Agent Session of a Participant on the execution
// platform, owned by the Participant's Work Item. Provisioning an already
// provisioned Session of the same Participant and Work Item succeeds without
// change.
type Sessions interface {
	ProvisionSession(ctx context.Context, session ParticipantSession) error
}

// ParticipantSession is the Agent Session of one Participant of a Work
// Item. The Work Item is the Session's platform owner.
type ParticipantSession struct {
	WorkItem    string
	Participant string
	Session     string
}

// PublicationTips records the proposed Git tip of a publish_changes
// reservation before it is pushed, so recovery can reconcile the push. The
// execution platform binding that owns the mutation ledger provides it.
type PublicationTips interface {
	RecordProposedPublicationTip(ctx context.Context, key execution.Key, mutationID, tip string) error
}

// Retention is the execution platform's retention of a Work Item's
// Participants after the Work Item ended (V1p r2, Q12, decision 8 of the V5
// tests).
//
// ScheduleRetention schedules the retention of every live Participant of
// the Work Item, the platform owner of kind OwnerKind whose ID is the Work
// Item's ID, and of their Agent Sessions, which then admit no Turn, and the
// collection of their state at a deadline. Scheduling the same token again
// with the same deadline changes nothing; while a Turn of the Work Item is
// unfinished, scheduling is ErrRetentionBusy.
//
// Reactivate cancels the Work Item's live retention before a new Attempt
// provisions an Agent Session, and returns the Participants whose retained
// state the platform already collected, which can never run again; a
// collection already in progress is an error to retry.
type Retention interface {
	ScheduleRetention(ctx context.Context, workItem, token string, deadline time.Time) error
	Reactivate(ctx context.Context, workItem string) (collected []string, err error)
}

// ErrRetentionBusy reports a Work Item whose Participant retention cannot
// be scheduled yet because one of its Turns is unfinished.
var ErrRetentionBusy = errors.New("the Work Item has an unfinished Turn")

// maxInfrastructureRetryLimit bounds Config.InfrastructureRetryLimit.
const maxInfrastructureRetryLimit = 10

// Config holds the coordinator's ports and policies.
type Config struct {
	Repositories repository.Repositories
	// Policies is the current Role Policy: a Turn's grant is exactly its
	// Role's tools, which Stages never narrow or widen.
	Policies role.PolicyCatalog
	Roles    role.Catalog
	GitHub   GitHub
	// Credential returns the Developer App's installation credential for a
	// repository.
	Credential func(ctx context.Context, owner, repository string) (string, error)
	// ReviewerCredential returns the Reviewer App's installation credential
	// for a repository, through which the coordinator observes the review
	// evidence of a review outcome (Q5). Without it no review outcome can
	// be declared.
	ReviewerCredential func(ctx context.Context, owner, repository string) (string, error)
	// Apps returns the bot logins of Omnigrex's own GitHub Apps, in no
	// particular order. Their events never trigger (Q16). They are
	// required: GitHub may report an App as a collaborator with write
	// permission, so these logins alone keep Omnigrex's own events from
	// triggering. They are resolved when needed, since only GitHub knows an
	// App's login; a binding is never applied without them.
	Apps func(ctx context.Context) ([]string, error)
	// DeveloperLogin returns the Developer App's bot login: only its
	// comments are Omnigrex's own (Q14). ReviewerLogin returns the Reviewer
	// App's bot login, the Reviewer authority of a native review (Q5). Both
	// are required and resolved from each App's own identity, never from
	// the order of Apps; no comment is deduplicated and no review evidence
	// is observed without them.
	DeveloperLogin func(ctx context.Context) (string, error)
	ReviewerLogin  func(ctx context.Context) (string, error)
	Deliveries     Deliveries
	Sessions       Sessions
	Turns          turnexecution.TurnRequests
	Results        turnexecution.ResultDeliveries
	Route          turnexecution.ResultRoute
	Gateway        *mcp.Gateway
	Publications   PublicationTips
	Operator       agentinstructions.Operator
	// StepBudget is the operator's step budget of a Turn whose Agent
	// Profile omits max_steps; its zero value is unlimited. The Work Item
	// records the fallback when it requests a Turn, so a changed fallback
	// never changes a requested Turn (decision 0045).
	StepBudget stepbudget.Limit
	// InfrastructureRetryLimit is how many times the coordinator retries a
	// Turn request whose Turn ended for an infrastructure cause, such as a
	// crashed Runtime Process or a failed launch, before the Work Item moves
	// to Human Handoff with cause TURN_FAILED (Q11): from 0, the zero value,
	// which retries nothing, to 10. An ending that would fail the same way
	// again is never retried.
	InfrastructureRetryLimit int
	// Retention is the platform's Participant retention: it schedules the
	// retention of a Work Item whose Issue was closed, and every new Attempt
	// after the first cancels it (Q12, V5 r1 D7), with ParticipantRetention
	// the time the Participants are retained before their collection. A
	// platform that retains no Participant after its Work Item ended, such
	// as the in-memory one, has no Retention, and the coordinator then
	// schedules and cancels none.
	Retention            Retention
	ParticipantRetention time.Duration
	// PathEnvironmentAllowlist names the path environment variables that a
	// repository Turn configuration may bind to its directories.
	PathEnvironmentAllowlist []string
	RemoteBase               gitremote.BaseURL
	Now                      func() time.Time
	// Logger reports the coordinator's decisions that it records durably,
	// such as an effect whose retries were exhausted; nil discards them.
	Logger *slog.Logger
}

// Coordinator is the configurable Workflow coordinator.
type Coordinator struct {
	config      Config
	definitions *definition.Loader
	profiles    *agentprofile.Loader
	// resumptions backs off the Work Items whose resumption failed in the
	// effect worker.
	resumptions *resumptionBackoff
}

// New validates config and returns the coordinator.
func New(config Config) (*Coordinator, error) {
	switch {
	case config.Repositories.Snapshots == nil || config.Repositories.WorkItems == nil:
		return nil, errors.New("coordinator: repositories are required")
	case len(config.Policies.Roles()) == 0 || len(config.Roles.IDs()) == 0:
		return nil, errors.New("coordinator: the Role catalog and Role Policy are required")
	case config.GitHub == nil || config.Credential == nil:
		return nil, errors.New("coordinator: GitHub and its credential are required")
	case config.Apps == nil:
		return nil, errors.New("coordinator: the bot logins of the Omnigrex Apps are required")
	case config.DeveloperLogin == nil || config.ReviewerLogin == nil:
		return nil, errors.New("coordinator: the bot logins of the Developer and Reviewer Apps are required")
	case config.Deliveries == nil:
		return nil, errors.New("coordinator: the webhook deliveries are required")
	case config.Sessions == nil || config.Turns == nil || config.Results == nil || config.Route == "":
		return nil, errors.New("coordinator: the execution platform ports and result route are required")
	case config.Gateway == nil || config.Publications == nil:
		return nil, errors.New("coordinator: the MCP gateway and publication tips are required")
	case config.RemoteBase.String() == "" || config.Now == nil:
		return nil, errors.New("coordinator: the Git remote base and clock are required")
	case config.InfrastructureRetryLimit < 0 || config.InfrastructureRetryLimit > maxInfrastructureRetryLimit:
		return nil, fmt.Errorf("coordinator: the infrastructure retry limit must be from 0 to %d", maxInfrastructureRetryLimit)
	case config.Retention != nil && config.ParticipantRetention <= 0:
		return nil, errors.New("coordinator: the Participant retention needs a positive retention duration")
	}
	if config.Logger == nil {
		config.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	source := contentSource{github: config.GitHub}
	return &Coordinator{
		config:      config,
		definitions: definition.NewLoader(source, config.Policies),
		profiles:    agentprofile.NewLoader(source, config.Policies, config.PathEnvironmentAllowlist...),
		resumptions: &resumptionBackoff{failed: map[string]resumptionFailure{}},
	}, nil
}

// apps resolves the bot logins of the Omnigrex Apps. No login, or a blank
// one, names no App, so it fails closed.
func (coordinator *Coordinator) apps(ctx context.Context) ([]string, error) {
	logins, err := coordinator.config.Apps(ctx)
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

// developerLogin resolves the Developer App's bot login.
func (coordinator *Coordinator) developerLogin(ctx context.Context) (string, error) {
	return appLogin(ctx, "Developer", coordinator.config.DeveloperLogin)
}

// reviewerLogin resolves the Reviewer App's bot login.
func (coordinator *Coordinator) reviewerLogin(ctx context.Context) (string, error) {
	return appLogin(ctx, "Reviewer", coordinator.config.ReviewerLogin)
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

// reviewerCredential returns the Reviewer App's credential of a repository.
func (coordinator *Coordinator) reviewerCredential(ctx context.Context, repository Repository) (string, error) {
	if coordinator.config.ReviewerCredential == nil {
		return "", errors.New("no Reviewer App credential is configured")
	}
	credential, err := coordinator.config.ReviewerCredential(ctx, repository.Owner, repository.Name)
	if err != nil {
		return "", fmt.Errorf("acquire the Reviewer App credential of %s/%s: %w", repository.Owner, repository.Name, err)
	}
	return credential, nil
}

// credential returns the Developer App's credential of a repository.
func (coordinator *Coordinator) credential(ctx context.Context, repository Repository) (string, error) {
	credential, err := coordinator.config.Credential(ctx, repository.Owner, repository.Name)
	if err != nil {
		return "", fmt.Errorf("acquire the Developer App credential of %s/%s: %w", repository.Owner, repository.Name, err)
	}
	return credential, nil
}

// contentSource reads repository content for the Definition and Agent
// Profile loaders. A directory the commit does not hold is empty.
type contentSource struct{ github GitHub }

func (source contentSource) ResolveDefaultBranchCommit(ctx context.Context, credential, owner, repository string) (string, error) {
	return source.github.ResolveDefaultBranchCommit(ctx, credential, owner, repository)
}

func (source contentSource) ListRepositoryDirectoryFiles(ctx context.Context, credential, owner, repository, directory, commitSHA string) ([]string, error) {
	files, err := source.github.ListRepositoryDirectoryFiles(ctx, credential, owner, repository, directory, commitSHA)
	if notFound(err) {
		return nil, nil
	}
	return files, err
}

func (source contentSource) FetchRepositoryFile(ctx context.Context, credential, owner, repository, path, commitSHA string) ([]byte, error) {
	return source.github.FetchRepositoryFile(ctx, credential, owner, repository, path, commitSHA)
}

func notFound(err error) bool {
	var apiError *githubapi.APIError
	return errors.As(err, &apiError) && apiError.StatusCode == http.StatusNotFound
}
