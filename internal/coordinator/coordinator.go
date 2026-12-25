// Package coordinator is the configurable Workflow coordinator (phase-two
// plan sections 3 and 6.4): it binds a Work Item to a repository-owned
// Workflow by the binding label omnigrex:workflow:<name> (Q9, Q16), starts
// an Attempt on the Workflow's Definition snapshot (Q8), activates the Stage
// of the built-in workflow.started event (Q11), runs each agent Stage as one
// Turn of its Participant on the Turn execution platform (Q19, Q22), records
// the outcome the Turn declares through complete_stage (Q5), chains Stages
// through the events that outcome and hook actions emit (Q4), runs the
// provider's actions as ordered durable effect jobs (Q14), and presents the
// Work Item's states through its provider level-based (Q19, Q28).
//
// The coordinator acts only through its ports: it receives the triggers of
// its integration provider (integration.Core), asks the provider to run its
// actions, to report the triggers it refuses, and to present its states,
// reads the Work Items' subjects, content, Change Proposals, and branches
// through it, and has it evaluate the github_checks Stages and observe the
// review evidence, and prepares each Turn through it: the collaboration
// channel, the repository the Turn works in, the provider's content of the
// prompt, and the provider's MCP scope and ports of the Turn and of its
// recovery (integration.Provider); and it uses the Work Item and snapshot
// repositories, the execution platform's Turn requests and result
// deliveries, the MCP gateway, and the Agent Session provisioning of the
// platform binding. It imports no provider package: a Work Item's
// Change Proposal reference and provider states are opaque to it.
package coordinator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/repoenvironment"
	"github.com/jozala/omnigrex/internal/role"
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

// Sessions provisions the Agent Session of a Participant on the execution
// platform, owned by the Participant's Work Item. Provisioning an already
// provisioned Session of the same Participant and Work Item succeeds without
// change.
type Sessions interface {
	ProvisionSession(ctx context.Context, session ParticipantSession) error
}

// ParticipantSession is the Agent Session of one Participant of a Work
// Item. The Work Item is the Session's platform owner. Environment reads
// the repository environment at the commit of the Attempt whose Turn first
// runs the Participant, nil when the repository declares none: the
// platform calls it only to provision a Session it does not hold yet, folds
// the environment into the Runtime Profile that it binds the new Session
// to, qualifies it, and records the contract, while a provisioned Session
// keeps its binding and costs no read (decision 0012, LL1). The platform
// reads no repository file itself.
type ParticipantSession struct {
	WorkItem    string
	Participant string
	Session     string
	Environment func(context.Context) (*repoenvironment.Definition, error)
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
	// Provider is the integration provider of the Work Items: the core
	// acts and presents its states only through it, and it delivers its
	// triggers to the core (Receive). Its Definition provider declares the
	// presentation labels that every Attempt records until V12.
	Provider integration.Provider
	// CollaborationOff turns GitHub collaboration off (UI-Q13): the
	// core treats every Work Item as one without a Linked Issue (issueOf), and
	// asks for nothing to be written to one.
	CollaborationOff bool
	Sessions         Sessions
	Turns            turnexecution.TurnRequests
	Results          turnexecution.ResultDeliveries
	// Exhaustions are the platform's exhaustion notices of the irreversible
	// Jobs of the route's Turn requests, which the coordinator reports as
	// safety reports (ReportExhaustions, decision 0074); a platform without
	// them has none to report.
	Exhaustions turnexecution.Exhaustions
	Route       turnexecution.ResultRoute
	Gateway     *mcp.Gateway
	Operator    agentinstructions.Operator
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
	Now                      func() time.Time
	// Logger reports the coordinator's decisions that it records durably,
	// such as an effect whose retries were exhausted; nil discards them.
	Logger *slog.Logger
	// Telemetry receives the coordinator's operations and Human Handoffs;
	// nil records nothing.
	Telemetry Telemetry
	// Redact is the deployment's secrets port (LL3): it returns text
	// without the deployment's secrets that an agent may hold, such as the
	// model provider credentials and the values of the subscription's
	// redactor. The core removes them, and the repository credentials of the
	// Turn that wrote the text, from the redacted copy of every summary it
	// accepts, which it alone logs and passes on by default; nil removes no
	// deployment secret.
	Redact func(text string) string
}

// Coordinator is the configurable Workflow coordinator.
type Coordinator struct {
	config      Config
	definitions *definition.Loader
	profiles    *agentprofile.Loader
	// resumptions backs off the Work Items whose resumption failed in the
	// effect worker.
	resumptions *resumptionBackoff
	// activity is what goes on now, for the UI.
	activity *activity
	// finding is held while FindRepositories runs, and guards foundAt, when it last
	// succeeded, or the zero time after a failure.
	finding sync.Mutex
	foundAt time.Time
	// gaps are the owners of whom the stored list may lack repositories, since
	// FindRepositories could not read theirs. It is nil until this process listed
	// them, and changes only while finding is held.
	gaps atomic.Pointer[[]integration.UnreadRepositories]
}

// New validates config and returns the coordinator.
func New(config Config) (*Coordinator, error) {
	switch {
	case config.Repositories.Snapshots == nil || config.Repositories.WorkItems == nil || config.Repositories.StartedWorkItems == nil:
		return nil, errors.New("coordinator: repositories are required")
	case len(config.Policies.Roles()) == 0 || len(config.Roles.IDs()) == 0:
		return nil, errors.New("coordinator: the Role catalog and Role Policy are required")
	case config.Provider == nil:
		return nil, errors.New("coordinator: the integration provider is required")
	case config.Sessions == nil || config.Turns == nil || config.Results == nil || config.Route == "":
		return nil, errors.New("coordinator: the execution platform ports and result route are required")
	case config.Gateway == nil:
		return nil, errors.New("coordinator: the MCP gateway is required")
	case config.Now == nil:
		return nil, errors.New("coordinator: the clock is required")
	case config.InfrastructureRetryLimit < 0 || config.InfrastructureRetryLimit > maxInfrastructureRetryLimit:
		return nil, fmt.Errorf("coordinator: the infrastructure retry limit must be from 0 to %d", maxInfrastructureRetryLimit)
	case config.Retention != nil && config.ParticipantRetention <= 0:
		return nil, errors.New("coordinator: the Participant retention needs a positive retention duration")
	}
	if config.Logger == nil {
		config.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Coordinator{
		config:      config,
		definitions: definition.NewLoader(config.Policies, config.Provider.DefinitionProvider()),
		profiles:    agentprofile.NewLoader(config.Policies, config.PathEnvironmentAllowlist...),
		resumptions: &resumptionBackoff{failed: map[string]resumptionFailure{}},
		activity:    newActivity(config.Repositories),
	}, nil
}

// reads opens the provider's reads of a Work Item's subject, for the
// trigger of delivery, or for any other work if delivery is "".
func (coordinator *Coordinator) reads(ctx context.Context, delivery string, workItem integration.WorkItemReference) (integration.Reads, error) {
	return coordinator.config.Provider.Reads(ctx, delivery, workItem)
}

// issueOf is the Linked Issue of item, or none. While GitHub
// collaboration is off, no Work Item has one, whatever is stored (UI-Q42).
func (coordinator *Coordinator) issueOf(item repository.WorkItem) repository.LinkedIssue {
	if coordinator.config.CollaborationOff {
		return repository.LinkedIssue{}
	}
	return item.Issue
}

// withoutIssue is why issueOf returns none, for the log.
func (coordinator *Coordinator) withoutIssue() string {
	if coordinator.config.CollaborationOff {
		return "GitHub collaboration is off"
	}
	return "the Work Item has no Linked Issue"
}

// referenceOf is the provider's reference of a stored Work Item.
func (coordinator *Coordinator) referenceOf(item repository.WorkItem) integration.WorkItemReference {
	return integration.WorkItemReference{ID: item.ID, Number: item.Number, Repository: item.Repository, Issue: coordinator.issueOf(item)}
}
