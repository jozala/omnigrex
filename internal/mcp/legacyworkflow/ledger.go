// Package legacyworkflow adapts the legacy fixed Workflow to the generic MCP
// gateway: the PostgreSQL ledger binding of one Agent Turn lease, the
// registration path that compiles and bounds the Role grant, the
// Workflow-owned planning and blocking tools, and the static composition of
// every tool group in advertisement order.
package legacyworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
)

// Store is the lease-fenced durable Turn state of the legacy ledger.
// *store.Store implements it and every optional port interface below.
type Store interface {
	// AgentTurnAuthority binds the lease's execution authority, shared with
	// the Session fence of the same execution.
	AgentTurnAuthority(store.AgentTurnLease) (execution.AuthorityFence, error)
	ReserveMutation(context.Context, store.AgentTurnLease, store.MutationSpec) (store.MutationReservation, error)
	AcknowledgeMutationReplay(context.Context, store.AgentTurnLease, string, store.MutationSpec) error
	StartMutation(context.Context, store.AgentTurnLease, string) (store.MutationReservation, error)
	CompleteMutation(context.Context, store.AgentTurnLease, string, json.RawMessage) error
	FailMutation(context.Context, store.AgentTurnLease, string, error) error
	MarkMutationUnknown(context.Context, store.AgentTurnLease, string, error) error
	RecordReadInvocation(context.Context, store.AgentTurnLease, store.ReadInvocation) (store.ReadInvocationRecord, error)
	RecordProposedPublicationTip(context.Context, store.AgentTurnLease, string, string) error
}

// The optional Store capabilities below back application ports. A Store
// without one fails the dependent tool closed with mcp.ErrToolDependency.
type (
	publicationReadStore interface {
		ListAgentTurnPublicationReads(context.Context, store.AgentTurnLease, bool) ([]store.MutationReservation, error)
	}
	snapshotFenceStore interface {
		WithSnapshotInstallationFence(context.Context, store.AgentTurnLease, execution.Key, func(context.Context) error) error
	}
	priorIntentStore interface {
		GetConfirmablePriorTerminalIntent(context.Context, store.AgentTurnLease, string) (store.MutationReservation, error)
		HasPriorSuccessfulReviewForTurn(context.Context, store.AgentTurnLease) (bool, error)
	}
	recordStore interface {
		GetCollaborationRecord(context.Context, string, string, string, string, int, int) (collaboration.RecordPage, error)
	}
	rejectionRecordStore interface {
		GetPlanningRejectionRecord(context.Context, string, string, string, string, int, int) (collaboration.RecordPage, error)
	}
	clarificationStore interface {
		SaveCollaborationArtifact(context.Context, store.AgentTurnLease, string, collaboration.RenderedPublication) error
		ConfirmClarificationPublication(context.Context, string, string, collaboration.Source) error
		RequestClarification(context.Context, store.AgentTurnLease, string, []collaboration.Question, func(collaboration.Round) error) (collaboration.Round, error)
	}
	resolutionStore interface {
		ResolveClarification(context.Context, store.AgentTurnLease, string, string, []collaboration.Resolution) error
	}
	assessmentStore interface {
		AssessHumanInput(context.Context, store.AgentTurnLease, string, []collaboration.Assessment) error
	}
	planningStore interface {
		ReservePlanningCheckpoint(context.Context, store.AgentTurnLease, string, collaboration.PlanningContent) (collaboration.PlanningRevision, error)
		ConfirmPlanningPublication(context.Context, string, string, collaboration.Source) error
		RejectPlanningPublication(context.Context, store.AgentTurnLease, string, string) error
	}
	planningCompletionStore interface {
		CompletePlanning(context.Context, store.AgentTurnLease, string, string, string, string, bool) error
	}
)

// TurnLedger is the registration-bound ledger of one Agent Turn lease. Its
// authority is the store's Agent Turn fence, and every operation runs under
// that fence.
type TurnLedger struct {
	fence execution.AuthorityFence
	lease store.AgentTurnLease
	db    Store

	mutex   sync.Mutex
	records map[string]store.MutationReservation
}

// String and GoString keep the lease's owner token out of formatted output.
func (*TurnLedger) String() string   { return "legacy Agent Turn ledger" }
func (*TurnLedger) GoString() string { return "legacyworkflow.TurnLedger{<lease redacted>}" }

// turnPorts is the application view of one TurnLedger that capabilities
// receive. It deliberately exposes no Ledger method, so a capability cannot
// reserve, settle, or record outside the gateway's per-Session serialization
// and drain.
type turnPorts struct{ ledger *TurnLedger }

func (turnPorts) String() string   { return "legacy Agent Turn ports" }
func (turnPorts) GoString() string { return "legacyworkflow.turnPorts{<lease redacted>}" }

// ports returns the capability view of this ledger.
func (ledger *TurnLedger) ports() turnPorts { return turnPorts{ledger: ledger} }

func (p turnPorts) Authority() execution.TurnAuthority { return p.ledger.Authority() }

var (
	_ mcp.Ledger                          = (*TurnLedger)(nil)
	_ mcp.TurnPorts                       = turnPorts{}
	_ mcpgithub.PublicationReadPorts      = turnPorts{}
	_ mcpgithub.PublicationTipPorts       = turnPorts{}
	_ mcpgithub.SnapshotInstallationPorts = turnPorts{}
	_ mcpgithub.ReviewHistoryPorts        = turnPorts{}
	_ mcpgithub.ReplaySourcePorts         = turnPorts{}
	_ PriorTerminalIntentPorts            = turnPorts{}
	_ planningPorts                       = turnPorts{}
	_ planningCompletionPorts             = turnPorts{}

	// *store.Store backs every optional port of the production binding.
	_ Store                   = (*store.Store)(nil)
	_ publicationReadStore    = (*store.Store)(nil)
	_ snapshotFenceStore      = (*store.Store)(nil)
	_ priorIntentStore        = (*store.Store)(nil)
	_ recordStore             = (*store.Store)(nil)
	_ rejectionRecordStore    = (*store.Store)(nil)
	_ clarificationStore      = (*store.Store)(nil)
	_ resolutionStore         = (*store.Store)(nil)
	_ assessmentStore         = (*store.Store)(nil)
	_ planningStore           = (*store.Store)(nil)
	_ planningCompletionStore = (*store.Store)(nil)
)

// NewLedger binds the durable ledger of one Agent Turn lease to the store's
// Agent Turn fence.
func NewLedger(database Store, lease store.AgentTurnLease) (*TurnLedger, error) {
	if database == nil {
		return nil, fmt.Errorf("%w: legacy Turn ledger", mcp.ErrInvalidConfiguration)
	}
	fence, err := database.AgentTurnAuthority(lease)
	if err != nil {
		return nil, fmt.Errorf("%w: legacy Turn ledger: %w", mcp.ErrInvalidConfiguration, err)
	}
	key := fence.Authority().Key
	if key.AgentTurnID == "" || key.AssignmentID == "" || key.AgentSessionID == "" || key.ExecutionEpoch <= 0 {
		return nil, fmt.Errorf("%w: legacy Turn ledger", mcp.ErrInvalidConfiguration)
	}
	return &TurnLedger{fence: fence, lease: lease, db: database, records: make(map[string]store.MutationReservation)}, nil
}

func (b *TurnLedger) Authority() execution.TurnAuthority { return b.fence.Authority() }

func (b *TurnLedger) Validate(ctx context.Context) error { return ledgerError(b.fence.Validate(ctx)) }

// authorityError classifies a lost Agent Turn fence or job lease as lost Turn
// authority, keeping the Store error, its chain, and its message. The generic
// gateway recognizes only the neutral classification.
func authorityError(err error) error {
	if errors.Is(err, store.ErrJobLeaseLost) && !errors.Is(err, execution.ErrAuthorityLost) {
		return lostAuthority{err}
	}
	return store.AuthorityError(err)
}

type lostAuthority struct{ error }

func (err lostAuthority) Unwrap() []error { return []error{err.error, execution.ErrAuthorityLost} }

// portResult classifies the error of a registration-bound port call.
func portResult[T any](value T, err error) (T, error) { return value, authorityError(err) }

// ledgerError maps durable Store outcomes to the neutral ledger contract,
// keeping the original chain for diagnostics.
func ledgerError(err error) error {
	if err == nil {
		return nil
	}
	if err = authorityError(err); errors.Is(err, execution.ErrAuthorityLost) {
		return err
	}
	for _, mapping := range []struct{ from, to error }{
		{store.ErrMutationOperationConflict, mcp.ErrMutationOperationConflict},
		{store.ErrMutationAdmissionClosed, mcp.ErrMutationAdmissionClosed},
		{store.ErrMutationStateConflict, mcp.ErrMutationStateConflict},
	} {
		if errors.Is(err, mapping.from) {
			return fmt.Errorf("%w: %w", mapping.to, err)
		}
	}
	return err
}

func mutationSpec(request mcp.MutationRequest) store.MutationSpec {
	return store.MutationSpec{
		OperationID: request.OperationID, ToolName: request.ToolName, Request: request.Arguments,
		ExternalService: request.Metadata.ExternalService, ExternalResourceID: request.Metadata.ExternalResourceID,
		ExpectedSHA: request.Metadata.ExpectedSHA,
	}
}

func (b *TurnLedger) ReserveMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, error) {
	record, err := b.db.ReserveMutation(ctx, b.lease, mutationSpec(request))
	if err != nil {
		var rejection *store.MutationReservationRejection
		if errors.As(err, &rejection) {
			return mcp.MutationReservation{}, admissionRejection(request.ToolName, rejection)
		}
		return mcp.MutationReservation{}, ledgerError(err)
	}
	b.mutex.Lock()
	b.records[record.ID] = record
	b.mutex.Unlock()
	return mcp.MutationReservation{
		ID: record.ID, Provenance: mcp.MutationProvenance{AgentTurnID: record.AgentTurnID, ExecutionEpoch: record.ExecutionEpoch},
		OperationID: record.OperationID, ToolName: record.ToolName, Arguments: append(json.RawMessage(nil), record.Request...),
		Metadata: mcp.MutationMetadata{
			ExternalService: record.ExternalService, ExternalResourceID: record.ExternalResourceID, ExpectedSHA: record.ExpectedSHA,
		},
		State: mcp.MutationState(record.State), Result: append(json.RawMessage(nil), record.Result...), LastError: record.LastError,
	}, nil
}

// admissionRejection supplies the safe agent-visible explanation of the
// legacy business admission rules, and the actionable result of a
// count-only clarification rejection.
func admissionRejection(tool string, rejection *store.MutationReservationRejection) *mcp.MutationRejection {
	mapped := &mcp.MutationRejection{Cause: ledgerError(rejection.Cause)}
	var validation *collaboration.RequestValidationError
	switch {
	case tool == mcp.ToolRequestClarification && errors.As(rejection.Cause, &validation) && validation.Code == "question_limit_exceeded":
		if result, err := collaboration.RequestRejectionResult(validation); err == nil {
			mapped.Result = result
		}
	case errors.Is(rejection.Cause, store.ErrUnresolvedClarification):
		mapped.Message = store.ErrUnresolvedClarification.Error()
	case errors.Is(rejection.Cause, store.ErrPendingHumanInput):
		mapped.Message = store.ErrPendingHumanInput.Error()
	}
	return mapped
}

func (b *TurnLedger) AcknowledgeReplay(ctx context.Context, sourceID string, request mcp.MutationRequest) error {
	return ledgerError(b.db.AcknowledgeMutationReplay(ctx, b.lease, sourceID, mutationSpec(request)))
}

func (b *TurnLedger) StartMutation(ctx context.Context, id string) error {
	_, err := b.db.StartMutation(ctx, b.lease, id)
	return ledgerError(err)
}

func (b *TurnLedger) CompleteMutation(ctx context.Context, id string, result json.RawMessage) error {
	return ledgerError(b.db.CompleteMutation(ctx, b.lease, id, result))
}

func (b *TurnLedger) FailMutation(ctx context.Context, id string, cause error) error {
	return ledgerError(b.db.FailMutation(ctx, b.lease, id, cause))
}

func (b *TurnLedger) MarkMutationUnknown(ctx context.Context, id string, cause error) error {
	return ledgerError(b.db.MarkMutationUnknown(ctx, b.lease, id, cause))
}

func (b *TurnLedger) RecordRead(ctx context.Context, read mcp.ReadEvidence) error {
	_, err := b.db.RecordReadInvocation(ctx, b.lease, store.ReadInvocation{
		ToolName: read.ToolName, Request: read.Request, Result: read.Result, LastError: read.LastError,
		StartedAt: read.StartedAt, FinishedAt: read.FinishedAt,
	})
	return ledgerError(err)
}

// ReplaySource returns the complete legacy record of a reservation that this
// ledger returned, including its publication evidence.
func (p turnPorts) ReplaySource(id string) (mcpgithub.PublicationRecord, bool) {
	p.ledger.mutex.Lock()
	defer p.ledger.mutex.Unlock()
	record, ok := p.ledger.records[id]
	return PublicationRecord(record), ok
}

func (p turnPorts) RecordProposedPublicationTip(ctx context.Context, mutationID, tip string) error {
	return authorityError(p.ledger.db.RecordProposedPublicationTip(ctx, p.ledger.lease, mutationID, tip))
}

func (p turnPorts) ListPublicationReads(ctx context.Context, includeReplays bool) ([]mcpgithub.PublicationRecord, error) {
	reads, ok := p.ledger.db.(publicationReadStore)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	mutations, err := portResult(reads.ListAgentTurnPublicationReads(ctx, p.ledger.lease, includeReplays))
	if err != nil {
		return nil, err
	}
	records := make([]mcpgithub.PublicationRecord, 0, len(mutations))
	for _, mutation := range mutations {
		records = append(records, PublicationRecord(mutation))
	}
	return records, nil
}

func (p turnPorts) WithSnapshotInstallationFence(ctx context.Context, key execution.Key, apply func(context.Context) error) error {
	fenced, ok := p.ledger.db.(snapshotFenceStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(fenced.WithSnapshotInstallationFence(ctx, p.ledger.lease, key, apply))
}

func (p turnPorts) HasPriorSuccessfulReview(ctx context.Context) (bool, error) {
	intents, ok := p.ledger.db.(priorIntentStore)
	if !ok {
		return false, mcp.ErrToolDependency
	}
	return portResult(intents.HasPriorSuccessfulReviewForTurn(ctx, p.ledger.lease))
}

func (p turnPorts) GetConfirmablePriorTerminalIntent(ctx context.Context, sourceID string) (store.MutationReservation, error) {
	intents, ok := p.ledger.db.(priorIntentStore)
	if !ok {
		return store.MutationReservation{}, mcp.ErrToolDependency
	}
	return portResult(intents.GetConfirmablePriorTerminalIntent(ctx, p.ledger.lease, sourceID))
}

func (p turnPorts) GetCollaborationRecord(ctx context.Context, workflowID, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error) {
	records, ok := p.ledger.db.(recordStore)
	if !ok {
		return collaboration.RecordPage{}, mcp.ErrToolDependency
	}
	return portResult(records.GetCollaborationRecord(ctx, workflowID, participant, turn, collection, index, offset))
}

func (p turnPorts) GetPlanningRejectionRecord(ctx context.Context, workflowID, participant, turn, rejection string, index, offset int) (collaboration.RecordPage, error) {
	records, ok := p.ledger.db.(rejectionRecordStore)
	if !ok {
		return collaboration.RecordPage{}, mcp.ErrToolDependency
	}
	return portResult(records.GetPlanningRejectionRecord(ctx, workflowID, participant, turn, rejection, index, offset))
}

func (p turnPorts) SaveCollaborationArtifact(ctx context.Context, id string, artifact collaboration.RenderedPublication) error {
	clarifications, ok := p.ledger.db.(clarificationStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(clarifications.SaveCollaborationArtifact(ctx, p.ledger.lease, id, artifact))
}

func (p turnPorts) ConfirmClarificationPublication(ctx context.Context, workflowID, roundID string, source collaboration.Source) error {
	clarifications, ok := p.ledger.db.(clarificationStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(clarifications.ConfirmClarificationPublication(ctx, workflowID, roundID, source))
}

func (p turnPorts) RequestClarification(ctx context.Context, operationID string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	clarifications, ok := p.ledger.db.(clarificationStore)
	if !ok {
		return collaboration.Round{}, mcp.ErrToolDependency
	}
	return portResult(clarifications.RequestClarification(ctx, p.ledger.lease, operationID, questions, preflight))
}

func (p turnPorts) ResolveClarification(ctx context.Context, operationID, roundID string, resolutions []collaboration.Resolution) error {
	resolver, ok := p.ledger.db.(resolutionStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(resolver.ResolveClarification(ctx, p.ledger.lease, operationID, roundID, resolutions))
}

func (p turnPorts) AssessHumanInput(ctx context.Context, operationID string, assessments []collaboration.Assessment) error {
	assessor, ok := p.ledger.db.(assessmentStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(assessor.AssessHumanInput(ctx, p.ledger.lease, operationID, assessments))
}

func (p turnPorts) ReservePlanningCheckpoint(ctx context.Context, operationID string, content collaboration.PlanningContent) (collaboration.PlanningRevision, error) {
	planning, ok := p.ledger.db.(planningStore)
	if !ok {
		return collaboration.PlanningRevision{}, mcp.ErrToolDependency
	}
	return portResult(planning.ReservePlanningCheckpoint(ctx, p.ledger.lease, operationID, content))
}

func (p turnPorts) ConfirmPlanningPublication(ctx context.Context, workflowID, id string, source collaboration.Source) error {
	planning, ok := p.ledger.db.(planningStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(planning.ConfirmPlanningPublication(ctx, workflowID, id, source))
}

func (p turnPorts) RejectPlanningPublication(ctx context.Context, id, reason string) error {
	planning, ok := p.ledger.db.(planningStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(planning.RejectPlanningPublication(ctx, p.ledger.lease, id, reason))
}

func (p turnPorts) CompletePlanning(ctx context.Context, operationID, revision, commit, evidence string, resolved bool) error {
	planning, ok := p.ledger.db.(planningCompletionStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return authorityError(planning.CompletePlanning(ctx, p.ledger.lease, operationID, revision, commit, evidence, resolved))
}
