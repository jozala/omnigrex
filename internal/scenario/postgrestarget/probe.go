package postgrestarget

// V1 PostgreSQL part, review fix round 1 (T1 and T4): a test reaches into
// one PostgreSQL target through its Probe. The Probe arms faults at the
// target's edges, which a scripted Hook arms while a Turn is live, and
// records what the production Store bindings of the target were handed.
// It never replaces a production component: the coordinator's repositories,
// the GitHub API client, the TurnSource, and mutation recovery stay the
// production ones, and the faults only change what the edges report.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Probe is a test's view into the PostgreSQL target of one Run. Its methods
// are safe for concurrent use.
type Probe struct {
	mutex sync.Mutex
	built *target

	losePullRequestResponse  bool
	loseReactivationResponse bool
	retentionBusy            bool
	declaration              *declarationFault
	cutCreation              bool
	cancelLinkRead           bool
	holdCompletion           bool
	saveFault                SaveFault
	collaboration            func(repository.Collaboration) repository.Collaboration

	claims     []store.TurnExecution
	recoveries []RecoveredMutation
}

// RecoveredMutation is one mutation recovery that the target's production
// recovery binding (store.CoordinatorExecutions) rebuilt: the recovered
// execution and reservation it was handed, and its error.
type RecoveredMutation struct {
	Execution   store.RecoveredExecution
	Reservation mcp.MutationReservation
	Err         error
}

// declarationFault is an armed unknown commit outcome of the next fenced
// Work Item write: committed reports whether the write is stored.
type declarationFault struct{ committed bool }

// NewProbed returns the factory of PostgreSQL targets of test t, as New
// does, and the Probe of the target that one Run builds from it.
func NewProbed(t testing.TB, observed *configurabletarget.Intake) (scenario.TargetFactory, *Probe) {
	t.Helper()
	probe := &Probe{}
	return factory(t, observed, probe), probe
}

// LosePullRequestResponse arms the loss of the response to the next Pull
// Request creation: the request reaches the fake GitHub, which opens the
// Pull Request, and the GitHub API client sees a connection reset instead
// of its response, so the outcome of open_pr is unknown.
func (probe *Probe) LosePullRequestResponse() {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.losePullRequestResponse = true
}

// LoseReactivationResponse arms the loss of the answer to the next
// reactivation of a Work Item's Participant retention: the production
// Retention cancels the Work Item's scheduled retention generations, and
// the coordinator sees a lost connection instead of its answer, so the
// release of the retention took effect without the coordinator knowing.
func (probe *Probe) LoseReactivationResponse() {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.loseReactivationResponse = true
}

// HoldRetentionBusy makes every scheduling of a Work Item's Participant
// retention answer coordinator.ErrRetentionBusy, as the platform answers
// while a Turn of the Work Item is unfinished, until it is called with
// false; the production Retention is not asked meanwhile.
func (probe *Probe) HoldRetentionBusy(busy bool) {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.retentionBusy = busy
}

// AmbiguousDeclaration arms an unknown commit outcome of the next fenced
// write of the coordinator's Work Items, the write of a complete_stage
// declaration: the write reports repository.ErrOutcomeUnknown, as the
// PostgreSQL binding reports a connection lost during COMMIT, after it was
// stored when committed, or without storing it.
func (probe *Probe) AmbiguousDeclaration(committed bool) {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.declaration = &declarationFault{committed: committed}
}

// CutWorkItemCreation arms an unknown commit outcome of the next creation
// of a coordinator Work Item, such as the binding of a Started Work Item:
// the creation reports repository.ErrOutcomeUnknown, as the PostgreSQL
// binding reports a connection lost during COMMIT, without storing it.
func (probe *Probe) CutWorkItemCreation() {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.cutCreation = true
}

// CancelStartedWorkItemRead arms the cancellation of the next read of a
// Started Work Item's link, as a coordinator that stops while a
// create_work_item call runs cancels it: the read fails with
// context.Canceled, so the call's outcome is unknown.
func (probe *Probe) CancelStartedWorkItemRead() {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.cancelLinkRead = true
}

// HoldStartedWorkItemCompletion keeps the effect worker from seeing any
// unbound Started Work Item until ReleaseStartedWorkItemCompletion, as an
// effect worker that has not looked yet: the coordinator's list of them
// is empty meanwhile.
func (probe *Probe) HoldStartedWorkItemCompletion() {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.holdCompletion = true
}

// ReleaseStartedWorkItemCompletion lets the effect worker see the unbound
// Started Work Items again.
func (probe *Probe) ReleaseStartedWorkItemCompletion() {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.holdCompletion = false
}

func (probe *Probe) completionHeld() bool {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	return probe.holdCompletion
}

// SaveFault decides whether a write of the coordinator's Work Items fails:
// given the stored aggregate and the one the write would store, a non-nil
// error fails the write with it, before anything is stored.
type SaveFault func(stored, next repository.WorkItem) error

// FailWorkItemSaves makes every write of the coordinator's Work Items,
// fenced or not, that fault returns an error for fail with that error and
// store nothing, as a database that keeps failing one kind of write does,
// until it is called with nil.
func (probe *Probe) FailWorkItemSaves(fault SaveFault) {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.saveFault = fault
}

// failedSave returns the error of fault for a write of next, if any.
func (probe *Probe) failedSave(ctx context.Context, items repository.WorkItems, next repository.WorkItem) error {
	probe.mutex.Lock()
	fault := probe.saveFault
	probe.mutex.Unlock()
	if fault == nil {
		return nil
	}
	stored, err := items.Get(ctx, next.ID)
	if err != nil {
		return err
	}
	return fault(stored, next)
}

// WrapCollaboration makes the coordinator use the collaboration that wrap
// returns for its own. It takes effect on a target that is built after it.
func (probe *Probe) WrapCollaboration(wrap func(repository.Collaboration) repository.Collaboration) {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.collaboration = wrap
}

// wrapped is the collaboration that the coordinator uses for its own.
func (probe *Probe) wrapped(own repository.Collaboration) repository.Collaboration {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	if probe.collaboration == nil {
		return own
	}
	return probe.collaboration(own)
}

// Executions is the production binding of the target's coordinator to the
// platform, which its TurnSource and mutation recovery use.
func (probe *Probe) Executions() store.CoordinatorExecutions {
	return probe.target().executions
}

// Database is the target's Store.
func (probe *Probe) Database() *store.Store { return probe.target().database }

// Pool is a direct connection pool to the target's database.
func (probe *Probe) Pool() *pgxpool.Pool { return probe.target().pool }

// Claimed returns every claimed Turn execution that the TurnSource handed
// to the production binding, in claim order.
func (probe *Probe) Claimed() []store.TurnExecution {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	return slices.Clone(probe.claims)
}

// Recovered returns every mutation recovery that mutation reconciliation
// asked the production binding for, in order.
func (probe *Probe) Recovered() []RecoveredMutation {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	return slices.Clone(probe.recoveries)
}

func (probe *Probe) target() *target {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	if probe.built == nil {
		panic("postgrestarget: the Probe's target was not built")
	}
	return probe.built
}

func (probe *Probe) attach(built *target) {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	probe.built = built
}

func (probe *Probe) takePullRequestFault() bool {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	armed := probe.losePullRequestResponse
	probe.losePullRequestResponse = false
	return armed
}

func (probe *Probe) takeReactivationFault() bool {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	armed := probe.loseReactivationResponse
	probe.loseReactivationResponse = false
	return armed
}

func (probe *Probe) retentionHeldBusy() bool {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	return probe.retentionBusy
}

func (probe *Probe) takeCreationFault() bool {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	armed := probe.cutCreation
	probe.cutCreation = false
	return armed
}

func (probe *Probe) takeLinkReadFault() bool {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	armed := probe.cancelLinkRead
	probe.cancelLinkRead = false
	return armed
}

func (probe *Probe) takeDeclarationFault() (declarationFault, bool) {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	if probe.declaration == nil {
		return declarationFault{}, false
	}
	fault := *probe.declaration
	probe.declaration = nil
	return fault, true
}

// faultyStartedWorkItems are the coordinator's PostgreSQL links of Started
// Work Items, whose next read is cancelled when armed.
type faultyStartedWorkItems struct {
	repository.StartedWorkItems
	probe *Probe
}

func (links faultyStartedWorkItems) Get(ctx context.Context, source, key string) (repository.StartedWorkItem, error) {
	if links.probe.takeLinkReadFault() {
		return repository.StartedWorkItem{}, fmt.Errorf("postgrestarget: read the Started Work Item %s: %w", key, context.Canceled)
	}
	return links.StartedWorkItems.Get(ctx, source, key)
}

func (links faultyStartedWorkItems) Unfinished(ctx context.Context, calledBefore time.Time, limit int) ([]repository.StartedWorkItem, error) {
	if links.probe.completionHeld() {
		return nil, nil
	}
	return links.StartedWorkItems.Unfinished(ctx, calledBefore, limit)
}

// observedExecutions is the production binding of the coordinator, which
// records what the platform hands it.
type observedExecutions struct {
	store.CoordinatorExecutions
	probe *Probe
}

var (
	_ store.TurnApplications   = observedExecutions{}
	_ store.MutationRecoveries = observedExecutions{}
)

func (executions observedExecutions) Bind(claimed store.TurnExecution) (turnexecution.TurnApplication, error) {
	executions.probe.mutex.Lock()
	executions.probe.claims = append(executions.probe.claims, claimed)
	executions.probe.mutex.Unlock()
	return executions.CoordinatorExecutions.Bind(claimed)
}

func (executions observedExecutions) Recovery(ctx context.Context, recovered store.RecoveredExecution, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	recovery, err := executions.CoordinatorExecutions.Recovery(ctx, recovered, reservation)
	executions.probe.mutex.Lock()
	executions.probe.recoveries = append(executions.probe.recoveries, RecoveredMutation{Execution: recovered, Reservation: reservation, Err: err})
	executions.probe.mutex.Unlock()
	return recovery, err
}

// faultyGitHub is the HTTP client of the GitHub API client, which loses the
// response of an armed Pull Request creation after the fake GitHub handled
// it.
type faultyGitHub struct {
	doer  githubapi.HTTPDoer
	probe *Probe
}

func (github faultyGitHub) Do(request *http.Request) (*http.Response, error) {
	creation := request.Method == http.MethodPost && request.URL.Path == "/repos/"+scenario.Owner+"/"+scenario.Repository+"/pulls"
	response, err := github.doer.Do(request)
	if err != nil || !creation || !github.probe.takePullRequestFault() {
		return response, err
	}
	_ = response.Body.Close()
	return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
}

// faultyRetention is the production Participant retention of the
// coordinator, which loses the answer of an armed reactivation after it
// took effect, and answers that a scheduling is busy while held so.
type faultyRetention struct {
	coordinator.Retention
	probe *Probe
}

func (retention faultyRetention) ScheduleRetention(ctx context.Context, workItem, token string, deadline time.Time) error {
	if retention.probe.retentionHeldBusy() {
		return fmt.Errorf("work item %s: %w", workItem, coordinator.ErrRetentionBusy)
	}
	return retention.Retention.ScheduleRetention(ctx, workItem, token, deadline)
}

func (retention faultyRetention) Reactivate(ctx context.Context, workItem string) ([]string, error) {
	collected, err := retention.Retention.Reactivate(ctx, workItem)
	if err != nil || !retention.probe.takeReactivationFault() {
		return collected, err
	}
	return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
}

// faultyWorkItems are the coordinator's PostgreSQL Work Items, whose next
// creation or fenced write reports an unknown commit outcome when armed, and whose
// writes fail as FailWorkItemSaves says.
type faultyWorkItems struct {
	repository.WorkItems
	probe *Probe
}

func (items faultyWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.probe.takeCreationFault() {
		return repository.WorkItem{}, fmt.Errorf("postgrestarget: commit Work Item %s: the connection was lost: %w", item.ID, repository.ErrOutcomeUnknown)
	}
	return items.WorkItems.Create(ctx, item)
}

func (items faultyWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if err := items.probe.failedSave(ctx, items.WorkItems, item); err != nil {
		return repository.WorkItem{}, err
	}
	return items.WorkItems.Save(ctx, item)
}

func (items faultyWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if err := items.probe.failedSave(ctx, items.WorkItems, item); err != nil {
		return repository.WorkItem{}, err
	}
	fault, armed := items.probe.takeDeclarationFault()
	if !armed {
		return items.WorkItems.SaveFenced(ctx, item, fence)
	}
	if fault.committed {
		if _, err := items.WorkItems.SaveFenced(ctx, item, fence); err != nil {
			return repository.WorkItem{}, err
		}
	}
	return repository.WorkItem{}, fmt.Errorf("postgrestarget: commit Work Item %s: the connection was lost: %w", item.ID, repository.ErrOutcomeUnknown)
}
