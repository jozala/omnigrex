// Package memory is the neutral in-memory binding of the technical execution
// platform's persistence ports: Turn request submission and cancellation,
// the execution claim and its authority, result publication and delivery,
// expired-execution recovery, and stale-runtime stop jobs. It implements the
// same port contracts as the PostgreSQL bindings without a Workflow graph,
// Store, application Profile, or GitHub identity. The coordinator supplies
// the trusted application hooks of each claimed Turn through Applications.
//
// It models the observable neutral contracts: leases, epochs, conditional
// transitions, operation identity, admission closure, pending-result
// exclusion, and replay. It does not reproduce SQL constraints, and it
// establishes neither database isolation nor durability.
// Mutation reconciliation is not bound here: a recovered execution whose
// mutations are still unsettled stays recovering and keeps its Session busy.
package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/uuidtext"
)

var (
	_ turnexecution.TurnRequests      = (*Platform)(nil)
	_ turnexecution.TurnSource        = (*Platform)(nil)
	_ turnexecution.ResultDeliveries  = (*Platform)(nil)
	_ turnexecution.ExpiredExecutions = (*Platform)(nil)
	_ turnexecution.StopJobs          = (*Platform)(nil)
)

// ErrInvalidConfig reports an invalid platform configuration or owner record.
var ErrInvalidConfig = errors.New("invalid memory execution platform configuration")

// cancelledBeforeClaimDiagnostic is the technical diagnostic of a request
// cancelled before its execution was claimed.
const cancelledBeforeClaimDiagnostic = "The Turn request was cancelled before its execution was claimed; no Runtime Process was launched."

// Config composes one memory platform.
type Config struct {
	// Routes are the result routes registered by composition.
	Routes []turnexecution.ResultRoute
	// Applications binds the coordinator's trusted hooks to each claimed Turn.
	Applications Applications
	// Now is the platform clock of leases and delivery availability. It
	// defaults to the wall clock; a scenario driver injects its own clock.
	Now func() time.Time
}

// Applications binds the trusted application hooks of one claimed Turn
// execution. It is the coordinator's side of the execution claim.
type Applications interface {
	Bind(Execution) (turnexecution.TurnApplication, error)
}

// Execution is one claimed Turn execution as its coordinator sees it.
type Execution struct {
	Request turnexecution.TurnRequest
	Key     execution.Key
	Runtime runtimeprofile.Binding
	// Ledger is the registration-bound mutation ledger of this execution.
	Ledger mcp.Ledger
	// Session is a fenced read of the current durable Session.
	Session func(context.Context) (session.Record, error)
	// Ports is the platform's capability view of Ledger: the review
	// history of the execution's Turn.
	Ports mcp.TurnPorts
}

// Session is an Agent Session owner record provisioned outside the port
// contract: its Participant, the Work Item that owns the Participant, "" when
// it has none, and its immutable Runtime Profile binding.
type Session struct {
	WorkItem      string
	ParticipantID string
	SessionID     string
	Runtime       runtimeprofile.Binding
}

// Platform is the memory binding of the execution platform's ports.
type Platform struct {
	applications Applications
	routes       map[turnexecution.ResultRoute]bool
	ledgers      *memoryledger.Ledgers
	now          func() time.Time

	mutex       sync.Mutex
	sessions    map[string]*sessionState
	requests    map[string]*requestState
	turns       []*turnState
	deliveries  []*deliveryState
	stops       []*stopJobState
	exhaustions []*exhaustionState
	generation  uint64
}

type sessionState struct {
	record   session.Record
	workItem string
	binding  runtimeprofile.Binding
}

type requestState struct {
	request   turnexecution.TurnRequest
	digest    string
	turn      *turnState
	cancelled bool
}

// New validates the configuration and returns an empty platform.
func New(config Config) (*Platform, error) {
	if config.Applications == nil || len(config.Routes) == 0 {
		return nil, fmt.Errorf("%w: applications and at least one result route are required", ErrInvalidConfig)
	}
	routes := make(map[turnexecution.ResultRoute]bool, len(config.Routes))
	for _, route := range config.Routes {
		if route == "" || strings.TrimSpace(string(route)) != string(route) || routes[route] {
			return nil, fmt.Errorf("%w: result route %q", ErrInvalidConfig, route)
		}
		routes[route] = true
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	return &Platform{
		applications: config.Applications, routes: routes, ledgers: memoryledger.New(), now: now,
		sessions: map[string]*sessionState{}, requests: map[string]*requestState{},
	}, nil
}

// ProvisionSession records a new Agent Session owner record. It is owner
// provisioning outside the port contract.
func (platform *Platform) ProvisionSession(owner Session) error {
	binding := owner.Runtime
	if !uuidtext.ValidCanonicalNonNil(owner.ParticipantID) || !uuidtext.ValidCanonicalNonNil(owner.SessionID) ||
		binding.Name == "" || binding.Version == "" || binding.ContentSHA256 == "" || binding.Image == "" {
		return fmt.Errorf("%w: Session owner record", ErrInvalidConfig)
	}
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	if platform.sessions[owner.SessionID] != nil {
		return fmt.Errorf("%w: duplicate Session %s", ErrInvalidConfig, owner.SessionID)
	}
	platform.sessions[owner.SessionID] = &sessionState{
		workItem: owner.WorkItem, binding: binding,
		record: session.Record{
			ID: owner.SessionID, ParticipantID: owner.ParticipantID,
			RuntimeProfileContentSHA256: binding.ContentSHA256, RuntimeImageDigest: binding.Image,
			Status: session.StatusCreating, ControlOwner: session.ControlAutomation, ControlRevision: 1,
			NextExecutionEpoch: 1,
		},
	}
	return nil
}

// Submit implements turnexecution.TurnRequests.
func (platform *Platform) Submit(_ context.Context, submitted turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	canonical, err := turnexecution.Canonicalize(submitted)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	if !platform.routes[canonical.Route] {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, canonical.Route)
	}
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	if existing := platform.requests[canonical.ID]; existing != nil {
		if existing.digest != canonical.Digest {
			return turnexecution.TurnAcceptance{}, turnexecution.ErrTurnRequestConflict
		}
		return turnexecution.TurnAcceptance{RequestID: canonical.ID, AgentTurnID: existing.turn.id, Existing: true}, nil
	}
	owner := platform.sessions[canonical.SessionID]
	if owner == nil {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: unknown Session", turnexecution.ErrTurnRequestInvalid)
	}
	// A retry names a request of its own Session. That request has ended
	// once the Session is no longer busy, which the check below requires.
	var retried *turnState
	if canonical.RetryOf != "" {
		previous := platform.requests[canonical.RetryOf]
		if previous == nil || previous.turn.session != owner {
			return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: a retry names a request of its own Session", turnexecution.ErrTurnRequestInvalid)
		}
		retried = previous.turn
	}
	for _, turn := range platform.turns {
		if turn.session == owner && turn.unfinished() {
			return turnexecution.TurnAcceptance{}, turnexecution.ErrSessionBusy
		}
	}
	request := &requestState{request: canonical.TurnRequest.Clone(), digest: canonical.Digest}
	epoch := owner.record.NextExecutionEpoch
	owner.record.NextExecutionEpoch++
	turn := &turnState{
		id: uuid.NewString(), request: request, session: owner, phase: phaseQueued, retryOf: retried,
		key: execution.Key{
			AssignmentID: owner.record.ParticipantID, AgentSessionID: owner.record.ID, ExecutionEpoch: epoch,
			RuntimeProfileName: owner.binding.Name, RuntimeProfileVersion: owner.binding.Version,
		},
		controlRevision: owner.record.ControlRevision,
	}
	turn.key.AgentTurnID = turn.id
	request.turn = turn
	platform.requests[canonical.ID] = request
	platform.turns = append(platform.turns, turn)
	return turnexecution.TurnAcceptance{RequestID: canonical.ID, AgentTurnID: turn.id}, nil
}

// Cancel implements turnexecution.TurnRequests. A request whose execution
// has not been claimed publishes its cancelled result at once; an executing
// Turn learns of the request through Refresh.
func (platform *Platform) Cancel(_ context.Context, requestID string) (turnexecution.TurnCancellation, error) {
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	request := platform.requests[requestID]
	if request == nil {
		return turnexecution.TurnCancellation{}, fmt.Errorf("%w: unknown request", turnexecution.ErrTurnRequestInvalid)
	}
	if turn := request.turn; turn.phase == phaseQueued {
		published, err := publication(turn, turnexecution.TechnicalResult{
			PromptError: turnexecution.PromptErrorCancellation, PromptDiagnostic: cancelledBeforeClaimDiagnostic,
		})
		if err != nil {
			return turnexecution.TurnCancellation{}, err
		}
		if err := platform.publishLocked(turn, published, 0); err != nil {
			return turnexecution.TurnCancellation{}, err
		}
	}
	request.cancelled = true
	return turnexecution.TurnCancellation{RequestID: requestID, AgentTurnID: request.turn.id}, nil
}

// Queued implements turnexecution.TurnRequests.
func (platform *Platform) Queued(_ context.Context, requestIDs []string) (map[string]bool, error) {
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	queued := map[string]bool{}
	for _, id := range requestIDs {
		if request := platform.requests[id]; request != nil && request.turn.phase == phaseQueued {
			queued[id] = true
		}
	}
	return queued, nil
}

// next returns a new lease generation. Callers hold the mutex.
func (platform *Platform) next() uint64 {
	platform.generation++
	return platform.generation
}

func validLease(duration time.Duration) bool {
	return duration > 0 && duration <= 365*24*time.Hour
}

func validOwner(owner string) bool {
	return owner != "" && strings.TrimSpace(owner) == owner
}

// Reads observes stored read evidence in Turn admission and call order. This
// memory binding is test support; production uses the PostgreSQL bindings.
func (platform *Platform) Reads() []mcp.ReadEvidence {
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	var reads []mcp.ReadEvidence
	for _, turn := range platform.turns {
		reads = append(reads, platform.ledgers.Reads(turn.key)...)
	}
	return reads
}
