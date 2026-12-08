package legacyworkflow

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"go.opentelemetry.io/otel/attribute"
)

// RecoveryContext is the capability context that the legacy recovery binding
// rebuilds for one fenced Turn execution: its GitHub Recovery, which also
// carries the legacy Workflow correlation that the clarification group reads.
type RecoveryContext struct {
	GitHub mcpgithub.Recovery
}

// CloneCapabilityContext implements mcp.CapabilityContext.
func (context RecoveryContext) CloneCapabilityContext() mcp.CapabilityContext {
	return RecoveryContext{GitHub: context.GitHub.Clone()}
}

// GitHubRecovery implements mcpgithub.RecoverySource.
func (context RecoveryContext) GitHubRecovery() mcpgithub.Recovery { return context.GitHub.Clone() }

// ClarificationScope implements clarification.ScopeSource.
func (context RecoveryContext) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.GitHub.WorkflowID, HeadSHA: context.GitHub.ExpectedHeadSHA}
}

// recoveryPorts are the application ports of one recovered Turn execution.
type recoveryPorts struct {
	authority execution.TurnAuthority
	ledger    clarification.RecoveryLedger
	record    mcpgithub.PublicationRecord
}

var (
	_ mcpgithub.RecoveredMutationPorts = recoveryPorts{}
	_ clarification.RecoveryPorts      = recoveryPorts{}

	// The Store is the recovery ledger with every optional capability the
	// clarification and planning recovery hooks assert.
	_ clarification.RequestRejectionLedger    = (*store.Store)(nil)
	_ clarification.PlanConfirmationLedger    = (*store.Store)(nil)
	_ clarification.NonPublicationLedger      = (*store.Store)(nil)
	_ clarification.ResolutionRejectionLedger = (*store.Store)(nil)
	_ clarification.AssessmentEffectLedger    = (*store.Store)(nil)
	_ PlanningLedger                          = (*store.Store)(nil)
	_ PlanningNonPublicationLedger            = (*store.Store)(nil)
	_ PlanningValidationLedger                = (*store.Store)(nil)
)

func (ports recoveryPorts) Authority() execution.TurnAuthority { return ports.authority }

func (ports recoveryPorts) CollaborationLedger() clarification.RecoveryLedger { return ports.ledger }

func (ports recoveryPorts) RecoveredMutation(id string) (mcpgithub.PublicationRecord, bool) {
	return ports.record, ports.record.ID == id
}

// RecoveryConfig binds mutation recovery of legacy Turns.
type RecoveryConfig struct {
	// Policies decide which tools a recovered Turn's Role may reconcile.
	Policies role.PolicyCatalog
	// Ledger is the collaboration ledger that clarification and planning
	// recovery reads; without it those mutations stay unresolved.
	Ledger clarification.RecoveryLedger
}

// recovery rebuilds the recovery scope and ports of one legacy reservation
// and rejects a reservation that the recovered Turn's Role may not reconcile.
func (config RecoveryConfig) recovery(reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (mcp.MutationRecovery, mcp.MutationReservation, error) {
	policies := config.Policies
	if len(policies.Roles()) == 0 {
		policies = role.BuiltinPolicyCatalog()
	}
	turn := reconciliation.Turn
	recovered := mcpgithub.Recovery{
		WorkflowID: reconciliation.WorkflowID, Role: role.ID(reconciliation.Role),
		Repository:           mcpgithub.RepositoryScope{ID: reconciliation.Repository.ID, Owner: reconciliation.Repository.Owner, Name: reconciliation.Repository.Name},
		Issue:                mcpgithub.IssueScope{ID: reconciliation.Issue.ID, Number: reconciliation.Issue.Number},
		TurnChangeProposalID: turn.ChangeProposalID, ExpectedHeadSHA: turn.ExpectedHeadSHA, ReviewerActorID: reconciliation.ReviewerActorID,
	}
	if proposal := reconciliation.ChangeProposal; proposal != nil {
		recovered.ChangeProposal = &mcpgithub.RecoveredChangeProposal{
			ID: proposal.ID, HeadRef: proposal.HeadRef, BaseRef: proposal.BaseRef,
			PullRequestID: proposal.PullRequestID, PullRequestNumber: proposal.PullRequestNumber,
		}
	}
	// Reconciliation reads durable external state only, so the recovered
	// scope carries no Runtime Profile identity.
	key := execution.Key{
		AssignmentID: turn.AgentParticipantID, AgentSessionID: turn.AgentSessionID, AgentTurnID: turn.ID, ExecutionEpoch: turn.ExecutionEpoch,
	}
	record := PublicationRecord(mutation)
	recovery := mcp.MutationRecovery{
		Scope: mcp.ToolScope{
			AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			Correlation: Correlation(reconciliation.WorkflowID, role.ID(reconciliation.Role), string(turn.Stage)),
			Context:     RecoveryContext{GitHub: recovered},
		},
		Ports:        recoveryPorts{authority: execution.TurnAuthority{Key: key}, ledger: config.Ledger, record: record},
		AllowedTools: mcpgithub.RecoveryGrant(policies, role.ID(reconciliation.Role)),
	}
	if !mcpgithub.ValidRecovery(policies, recovery.Scope, recovery.Ports, record.MutationReservation) {
		return mcp.MutationRecovery{}, mcp.MutationReservation{}, mcp.ErrInvalidMutationReconciliation
	}
	return recovery, record.MutationReservation, nil
}

// Reconciliation is the outcome of one legacy reservation reconciled through
// the capability that owns its tool, as a Store outcome when one was proved.
type Reconciliation struct {
	Disposition mcp.ReconciliationDisposition
	Outcome     store.RecoveredMutationOutcome
}

// Reconciler reconciles legacy Store reservations through the gateway's
// capability reconciliation hooks.
type Reconciler struct {
	gateway turnexecution.MutationReconciler
	config  RecoveryConfig
}

// NewReconciler binds legacy reconciliation to the gateway.
func NewReconciler(gateway turnexecution.MutationReconciler, config RecoveryConfig) (*Reconciler, error) {
	if interfaceNil(gateway) {
		return nil, mcp.ErrInvalidConfiguration
	}
	return &Reconciler{gateway: gateway, config: config}, nil
}

// Reconcile resolves one durable reservation without repeating its mutation request.
func (reconciler *Reconciler) Reconcile(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (Reconciliation, error) {
	recovery, reservation, err := reconciler.config.recovery(reconciliation, mutation)
	if err != nil {
		return Reconciliation{}, err
	}
	reconciled, err := reconciler.gateway.ReconcileMutation(ctx, recovery, reservation)
	if err != nil {
		return Reconciliation{}, err
	}
	return Reconciliation{Disposition: reconciled.Disposition, Outcome: recoveredOutcome(reconciled)}, nil
}

func recoveredOutcome(reconciled mcp.MutationReconciliation) store.RecoveredMutationOutcome {
	switch reconciled.Disposition {
	case mcp.ReconciliationFound:
		return store.RecoveredMutationOutcome{State: store.MutationSucceeded, Result: reconciled.Result}
	case mcp.ReconciliationDefinitelyFailed:
		return store.RecoveredMutationOutcome{State: store.MutationFailed, LastError: reconciled.LastError}
	}
	return store.RecoveredMutationOutcome{}
}

// RecoveryStore is the durable recovery-job boundary of legacy mutation recovery.
type RecoveryStore interface {
	ClaimJobKind(context.Context, string, string, string, time.Duration) (*store.JobLease, error)
	HeartbeatJob(context.Context, store.JobLease, time.Duration) error
	GetAgentTurnMutationReconciliationContext(context.Context, store.JobLease) (store.AgentTurnMutationReconciliationContext, error)
	ListAgentTurnMutationsForReconciliation(context.Context, store.JobLease) ([]store.MutationReservation, error)
	ReconcileRecoveredMutation(context.Context, store.JobLease, string, store.RecoveredMutationOutcome) (store.MutationReservation, error)
	CompleteAgentTurnMutationReconciliation(context.Context, store.JobLease) (store.AgentTurnRecovery, error)
	AcknowledgeAgentTurnMutationReconciliationFailure(context.Context, store.JobLease, error, time.Duration) (store.AgentTurnMutationReconciliationAcknowledgement, error)
	CompleteAgentTurnRecovery(context.Context, string, int64) (store.AgentTurnRecovery, error)
}

var _ RecoveryStore = (*store.Store)(nil)

// MutationRecoveryStore is the durable boundary of legacy mutation recovery:
// its recovery jobs, and the collaboration ledger that clarification and
// planning recovery read.
type MutationRecoveryStore interface {
	RecoveryStore
	clarification.RecoveryLedger
}

// StoreRecovery is the legacy mutation recovery of one Store that is both the
// recovery job boundary and the collaboration ledger, so its ledger cannot be
// omitted. The recovery Worker and Issue closure settlement share it.
type StoreRecovery struct {
	durable MutationRecoveryStore
	config  RecoveryConfig
}

// NewStoreRecovery binds legacy mutation recovery to durable. Each recovered
// Turn's tool grant comes from policies.
func NewStoreRecovery(durable MutationRecoveryStore, policies role.PolicyCatalog) (StoreRecovery, error) {
	if interfaceNil(durable) {
		return StoreRecovery{}, mcp.ErrInvalidConfiguration
	}
	return StoreRecovery{durable: durable, config: RecoveryConfig{Policies: policies, Ledger: durable}}, nil
}

// Reconciler binds reconciliation of single Store reservations, as Issue
// closure settlement uses it, to the gateway.
func (recovery StoreRecovery) Reconciler(gateway turnexecution.MutationReconciler) (*Reconciler, error) {
	if recovery.durable == nil {
		return nil, mcp.ErrInvalidConfiguration
	}
	return NewReconciler(gateway, recovery.config)
}

// NewMutationRecoveryWorker composes the mutation recovery Worker over the
// RECONCILE_AGENT_TURN_MUTATIONS jobs of recovery's Store; each mutation
// reconciles through the gateway's capability hooks.
func NewMutationRecoveryWorker(recovery StoreRecovery, gateway turnexecution.MutationReconciler, config turnexecution.MutationRecoveryWorkerConfig) (*turnexecution.MutationRecoveryWorker, error) {
	if recovery.durable == nil {
		return nil, turnexecution.ErrInvalidMutationRecoveryWorker
	}
	return turnexecution.NewMutationRecoveryWorker(RecoveryJobs(recovery.durable, recovery.config), gateway, config)
}

// RecoveryJobs binds the mutation recovery Worker to RECONCILE_AGENT_TURN_MUTATIONS jobs.
func RecoveryJobs(durable RecoveryStore, config RecoveryConfig) turnexecution.MutationReconciliationJobs {
	return recoveryJobs{store: durable, config: config}
}

type recoveryJobs struct {
	store  RecoveryStore
	config RecoveryConfig
}

func (jobs recoveryJobs) ClaimMutationReconciliation(ctx context.Context, owner string, leaseDuration time.Duration) (turnexecution.MutationReconciliationJob, bool, error) {
	lease, err := jobs.store.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.ReconcileAgentTurnMutationsJobKind, owner, leaseDuration)
	if err != nil || lease == nil {
		return nil, false, err
	}
	return &recoveryJob{store: jobs.store, config: jobs.config, lease: *lease}, true, nil
}

type recoveryJob struct {
	store          RecoveryStore
	config         RecoveryConfig
	lease          store.JobLease
	reconciliation store.AgentTurnMutationReconciliationContext
	mutations      map[string]store.MutationReservation
	previous       int64
}

func (job *recoveryJob) String() string   { return "mutation reconciliation job" }
func (job *recoveryJob) GoString() string { return "legacyworkflow.recoveryJob{<lease redacted>}" }

func (job *recoveryJob) Attributes() []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("workflow_id", job.lease.WorkflowID), attribute.String("agent_participant_id", job.lease.AgentParticipantID),
		attribute.String("agent_session_id", job.lease.AgentSessionID), attribute.String("agent_turn_id", job.lease.AgentTurnID),
	}
}

func (job *recoveryJob) Heartbeat(ctx context.Context, extension time.Duration) error {
	return recoveryJobError(job.store.HeartbeatJob(ctx, job.lease, extension))
}

func (job *recoveryJob) Prepare(ctx context.Context) ([]attribute.KeyValue, error) {
	reconciliation, err := job.store.GetAgentTurnMutationReconciliationContext(ctx, job.lease)
	if err != nil {
		return nil, recoveryJobError(err)
	}
	job.reconciliation = reconciliation
	return []attribute.KeyValue{attribute.String("role", string(reconciliation.Role)), attribute.String("stage", string(reconciliation.Turn.Stage)),
		attribute.String("agent_participant_id", reconciliation.Turn.AgentParticipantID)}, nil
}

func (job *recoveryJob) Mutations(ctx context.Context) ([]mcp.MutationReservation, error) {
	mutations, err := job.store.ListAgentTurnMutationsForReconciliation(ctx, job.lease)
	if err != nil {
		return nil, recoveryJobError(err)
	}
	job.mutations = make(map[string]store.MutationReservation, len(mutations))
	reservations := make([]mcp.MutationReservation, 0, len(mutations))
	for _, mutation := range mutations {
		job.mutations[mutation.ID] = mutation
		reservations = append(reservations, PublicationRecord(mutation).MutationReservation)
	}
	return reservations, nil
}

// Recovery rebuilds the recovery of the next mutation, which must follow the
// previous one in invocation order.
func (job *recoveryJob) Recovery(_ context.Context, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	mutation, ok := job.mutations[reservation.ID]
	if !ok || mutation.InvocationNumber <= job.previous {
		return mcp.MutationRecovery{}, errors.New("mutation reconciliation order is invalid")
	}
	job.previous = mutation.InvocationNumber
	recovery, _, err := job.config.recovery(job.reconciliation, mutation)
	return recovery, err
}

func (job *recoveryJob) RecordOutcome(ctx context.Context, id string, reconciled mcp.MutationReconciliation) error {
	_, err := job.store.ReconcileRecoveredMutation(ctx, job.lease, id, recoveredOutcome(reconciled))
	return recoveryJobError(err)
}

func (job *recoveryJob) Complete(ctx context.Context) error {
	_, err := job.store.CompleteAgentTurnMutationReconciliation(ctx, job.lease)
	return recoveryJobError(err)
}

// CompleteRecovery completes the recovery of the job's Turn execution.
func (job *recoveryJob) CompleteRecovery(ctx context.Context) error {
	_, err := job.store.CompleteAgentTurnRecovery(ctx, job.lease.AgentTurnID, job.lease.ExecutionEpoch)
	return recoveryJobError(err)
}

func (job *recoveryJob) AcknowledgeFailure(ctx context.Context, cause error, retryDelay time.Duration) (turnexecution.MutationReconciliationFailure, error) {
	acknowledgement, err := job.store.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, job.lease, cause, retryDelay)
	if err != nil {
		return turnexecution.MutationReconciliationFailure{}, recoveryJobError(err)
	}
	return turnexecution.MutationReconciliationFailure{
		Escalated: acknowledgement.Escalated,
		Attributes: []attribute.KeyValue{
			attribute.Int("unresolved_mutation_count", acknowledgement.UnresolvedMutationCount),
			attribute.Int("successful_verification_count", acknowledgement.SuccessfulVerificationCount),
			attribute.Int("verification_candidate_count", acknowledgement.VerificationCandidateCount),
		},
	}, nil
}

// recoveryJobError classifies a lost job lease or recovery fence as
// execution.ErrAuthorityLost and an unsettled recovery as
// turnexecution.ErrRecoveryUnsettled, keeping the concrete error.
func recoveryJobError(err error) error {
	err = store.StopJobError(err)
	if errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) && !errors.Is(err, turnexecution.ErrRecoveryUnsettled) {
		return classified{err: err, class: turnexecution.ErrRecoveryUnsettled}
	}
	return err
}

type classified struct{ err, class error }

func (err classified) Error() string   { return err.err.Error() }
func (err classified) Unwrap() []error { return []error{err.err, err.class} }

// PublicationRecord is the neutral reservation of a legacy record with its
// publication evidence.
func PublicationRecord(mutation store.MutationReservation) mcpgithub.PublicationRecord {
	return mcpgithub.PublicationRecord{
		MutationReservation: mcp.MutationReservation{
			ID: mutation.ID, Provenance: mcp.MutationProvenance{AgentTurnID: mutation.AgentTurnID, ExecutionEpoch: mutation.ExecutionEpoch},
			OperationID: mutation.OperationID, ToolName: mutation.ToolName, Arguments: mutation.Request,
			Metadata: mcp.MutationMetadata{ExternalService: mutation.ExternalService, ExternalResourceID: mutation.ExternalResourceID, ExpectedSHA: mutation.ExpectedSHA},
			State:    mcp.MutationState(mutation.State), Result: mutation.Result, LastError: mutation.LastError,
		},
		InvocationNumber: mutation.InvocationNumber, ProposedSHA: mutation.ProposedSHA, HistoryPublication: mutation.HistoryPublication,
	}
}

func interfaceNil(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}
