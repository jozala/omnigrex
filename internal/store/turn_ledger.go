package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

var (
	_ mcp.Ledger                          = (*turnLedger)(nil)
	_ mcp.TurnPorts                       = turnPorts{}
	_ mcpgithub.PublicationReadPorts      = turnPorts{}
	_ mcpgithub.PublishedHeadPorts        = turnPorts{}
	_ mcpgithub.PublicationTipPorts       = turnPorts{}
	_ mcpgithub.SnapshotInstallationPorts = turnPorts{}
	_ mcpgithub.ReviewHistoryPorts        = turnPorts{}
	_ mcpgithub.ReplaySourcePorts         = turnPorts{}
	_ clarification.RecordPorts           = turnPorts{}
	_ clarification.RequestPorts          = turnPorts{}
	_ clarification.ResolutionPorts       = turnPorts{}
	_ clarification.AssessmentPorts       = turnPorts{}

	// The Store is the owner-keyed collaboration ledger that clarification
	// recovery reads, with every optional capability its hooks assert.
	_ clarification.RecoveryLedger            = (*Store)(nil)
	_ clarification.RequestRejectionLedger    = (*Store)(nil)
	_ clarification.NonPublicationLedger      = (*Store)(nil)
	_ clarification.ResolutionRejectionLedger = (*Store)(nil)
	_ clarification.AssessmentEffectLedger    = (*Store)(nil)
)

// turnLedger is the registration-bound mutation ledger of one claimed Turn
// execution. Its authority is the store's Agent Turn fence, and every
// operation runs under that fence.
type turnLedger struct {
	fence execution.AuthorityFence
	lease AgentTurnLease
	store *Store

	mutex   sync.Mutex
	records map[string]MutationReservation
}

func (*turnLedger) String() string   { return "Agent Turn ledger" }
func (*turnLedger) GoString() string { return "store.turnLedger{<lease redacted>}" }

func (store *Store) newTurnLedger(lease AgentTurnLease) (*turnLedger, error) {
	fence, err := store.AgentTurnAuthority(lease)
	if err != nil {
		return nil, fmt.Errorf("%w: Agent Turn ledger: %w", mcp.ErrInvalidConfiguration, err)
	}
	return &turnLedger{fence: fence, lease: lease, store: store, records: make(map[string]MutationReservation)}, nil
}

func (ledger *turnLedger) Authority() execution.TurnAuthority { return ledger.fence.Authority() }

func (ledger *turnLedger) Validate(ctx context.Context) error {
	return ledgerError(ledger.fence.Validate(ctx))
}

func (ledger *turnLedger) ReserveMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, error) {
	record, err := ledger.store.ReserveMutation(ctx, ledger.lease, MutationSpec{
		OperationID: request.OperationID, ToolName: request.ToolName, Request: request.Arguments,
		ExternalService: request.Metadata.ExternalService, ExternalResourceID: request.Metadata.ExternalResourceID,
		ExpectedSHA: request.Metadata.ExpectedSHA,
	})
	if err != nil {
		var rejection *MutationReservationRejection
		if errors.As(err, &rejection) {
			return mcp.MutationReservation{}, admissionRejection(request.ToolName, rejection)
		}
		return mcp.MutationReservation{}, ledgerError(err)
	}
	ledger.mutex.Lock()
	ledger.records[record.ID] = record
	ledger.mutex.Unlock()
	return publicationRecord(record).MutationReservation, nil
}

// FindMutation implements mcp.MutationFinder: the existing reservation of the
// operation by this Turn, which ReserveMutation would return.
func (ledger *turnLedger) FindMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, bool, error) {
	record, found, err := ledger.store.FindMutation(ctx, ledger.lease, request.ToolName, request.OperationID)
	if err != nil || !found {
		return mcp.MutationReservation{}, false, ledgerError(err)
	}
	return publicationRecord(record).MutationReservation, true, nil
}

// AcknowledgeReplay implements mcp.Ledger: only a settled reservation of a
// retried Turn of this Turn's operation lineage replays.
func (ledger *turnLedger) AcknowledgeReplay(ctx context.Context, id string, request mcp.MutationRequest) error {
	return ledgerError(ledger.store.AcknowledgeMutationReplay(ctx, ledger.lease, id, MutationSpec{
		OperationID: request.OperationID, ToolName: request.ToolName, Request: request.Arguments,
	}))
}

func (ledger *turnLedger) StartMutation(ctx context.Context, id string) error {
	_, err := ledger.store.StartMutation(ctx, ledger.lease, id)
	return ledgerError(err)
}

func (ledger *turnLedger) CompleteMutation(ctx context.Context, id string, result json.RawMessage) error {
	return ledgerError(ledger.store.CompleteMutation(ctx, ledger.lease, id, result))
}

func (ledger *turnLedger) FailMutation(ctx context.Context, id string, cause error) error {
	return ledgerError(ledger.store.FailMutation(ctx, ledger.lease, id, cause))
}

func (ledger *turnLedger) MarkMutationUnknown(ctx context.Context, id string, cause error) error {
	return ledgerError(ledger.store.MarkMutationUnknown(ctx, ledger.lease, id, cause))
}

func (ledger *turnLedger) RecordRead(ctx context.Context, read mcp.ReadEvidence) error {
	_, err := ledger.store.RecordReadInvocation(ctx, ledger.lease, ReadInvocation{
		ToolName: read.ToolName, Request: read.Request, Result: read.Result, LastError: read.LastError,
		StartedAt: read.StartedAt, FinishedAt: read.FinishedAt,
	})
	return ledgerError(err)
}

// admissionRejection maps a definite admission rejection, and supplies the
// actionable result of a count-only clarification rejection.
func admissionRejection(tool string, rejection *MutationReservationRejection) *mcp.MutationRejection {
	mapped := &mcp.MutationRejection{Cause: ledgerError(rejection.Cause)}
	var validation *collaboration.RequestValidationError
	switch {
	case tool == mcp.ToolRequestClarification && errors.As(rejection.Cause, &validation) && validation.Code == "question_limit_exceeded":
		if result, err := collaboration.RequestRejectionResult(validation); err == nil {
			mapped.Result = result
		}
	}
	return mapped
}

// portError classifies a lost Agent Turn fence or job lease as lost Turn
// authority, keeping the store error, its chain, and its message.
func portError(err error) error {
	if errors.Is(err, ErrJobLeaseLost) && !errors.Is(err, execution.ErrAuthorityLost) {
		return classifiedError{err: err, class: execution.ErrAuthorityLost}
	}
	return AuthorityError(err)
}

// ledgerError maps durable store outcomes to the neutral ledger contract,
// keeping the original chain for diagnostics.
func ledgerError(err error) error {
	if err == nil {
		return nil
	}
	if err = portError(err); errors.Is(err, execution.ErrAuthorityLost) {
		return err
	}
	for _, mapping := range []struct{ from, to error }{
		{ErrMutationOperationConflict, mcp.ErrMutationOperationConflict},
		{ErrMutationAdmissionClosed, mcp.ErrMutationAdmissionClosed},
		{ErrMutationStateConflict, mcp.ErrMutationStateConflict},
	} {
		if errors.Is(err, mapping.from) {
			return fmt.Errorf("%w: %w", mapping.to, err)
		}
	}
	return err
}

// publicationRecord is the neutral reservation of a durable mutation with its
// publication evidence.
func publicationRecord(mutation MutationReservation) mcpgithub.PublicationRecord {
	return mcpgithub.PublicationRecord{
		MutationReservation: mcp.MutationReservation{
			ID: mutation.ID, Provenance: mcp.MutationProvenance{AgentTurnID: mutation.AgentTurnID, ExecutionEpoch: mutation.ExecutionEpoch},
			OperationID: mutation.OperationID, ToolName: mutation.ToolName, Arguments: append(json.RawMessage(nil), mutation.Request...),
			Metadata: mcp.MutationMetadata{
				ExternalService: mutation.ExternalService, ExternalResourceID: mutation.ExternalResourceID, ExpectedSHA: mutation.ExpectedSHA,
			},
			State: mcp.MutationState(mutation.State), Result: append(json.RawMessage(nil), mutation.Result...), LastError: mutation.LastError,
		},
		InvocationNumber: mutation.InvocationNumber, ProposedSHA: mutation.ProposedSHA, HistoryPublication: mutation.HistoryPublication,
	}
}

// turnPorts is the application view of one turnLedger that capabilities
// receive. It deliberately exposes no Ledger method, so a capability cannot
// reserve, settle, or record outside the gateway's per-Session serialization
// and drain.
type turnPorts struct{ ledger *turnLedger }

func (turnPorts) String() string   { return "Agent Turn ports" }
func (turnPorts) GoString() string { return "store.turnPorts{<lease redacted>}" }

func (ledger *turnLedger) ports() turnPorts { return turnPorts{ledger: ledger} }

func (ports turnPorts) Authority() execution.TurnAuthority { return ports.ledger.Authority() }

// ReplaySource returns the complete record of a reservation that this
// ledger returned, including its publication evidence.
func (ports turnPorts) ReplaySource(id string) (mcpgithub.PublicationRecord, bool) {
	ports.ledger.mutex.Lock()
	defer ports.ledger.mutex.Unlock()
	record, ok := ports.ledger.records[id]
	return publicationRecord(record), ok
}

func (ports turnPorts) RecordProposedPublicationTip(ctx context.Context, mutationID, tip string) error {
	return portError(ports.ledger.store.RecordProposedPublicationTip(ctx, ports.ledger.lease, mutationID, tip))
}

// ListPublicationReads returns the execution's successful publication
// evidence, with includeReplays also that of the retried Turns of its
// operation lineage, whose reservations it replays.
func (ports turnPorts) ListPublicationReads(ctx context.Context, includeReplays bool) ([]mcpgithub.PublicationRecord, error) {
	list := ports.ledger.store.ListAgentTurnPublicationReads
	if includeReplays {
		list = ports.ledger.store.ListAgentTurnLineagePublicationReads
	}
	mutations, err := list(ctx, ports.ledger.lease)
	if err != nil {
		return nil, portError(err)
	}
	records := make([]mcpgithub.PublicationRecord, 0, len(mutations))
	for _, mutation := range mutations {
		records = append(records, publicationRecord(mutation))
	}
	return records, nil
}

// HasPublishedHead implements mcpgithub.PublishedHeadPorts.
func (ports turnPorts) HasPublishedHead(ctx context.Context, head string) (bool, error) {
	published, err := ports.ledger.store.HasOwnerPublishedHead(ctx, ports.ledger.lease, head)
	return published, portError(err)
}

func (ports turnPorts) WithSnapshotInstallationFence(ctx context.Context, key execution.Key, apply func(context.Context) error) error {
	return portError(ports.ledger.store.WithSnapshotInstallationFence(ctx, ports.ledger.lease, key, apply))
}

// HasPriorSuccessfulReview reports whether this Turn already submitted a
// review successfully.
func (ports turnPorts) HasPriorSuccessfulReview(ctx context.Context) (bool, error) {
	var exists bool
	err := ports.ledger.store.withLockedAgentTurnLease(ctx, ports.ledger.lease, "inspect prior submitted review", func(tx pgx.Tx, turn lockedTurn) error {
		if turn.Status != AgentTurnRunning || !turn.MutationAdmissionOpen {
			return ErrMutationAdmissionClosed
		}
		return tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM tool_invocations
    WHERE agent_turn_id = $1 AND kind = 'MUTATION' AND state = 'SUCCEEDED' AND tool_name = 'submit_review'
)`, turn.ID).Scan(&exists)
	})
	return exists, portError(err)
}

func (ports turnPorts) GetCollaborationRecord(ctx context.Context, ownerID, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error) {
	page, err := ports.ledger.store.GetCollaborationRecord(ctx, ownerID, participant, turn, collection, index, offset)
	return page, portError(err)
}

func (ports turnPorts) ConfirmClarificationPublication(ctx context.Context, ownerID, roundID string, source collaboration.Source) error {
	return portError(ports.ledger.store.ConfirmClarificationPublication(ctx, ownerID, roundID, source))
}

func (ports turnPorts) RequestClarification(ctx context.Context, operationID, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	round, err := ports.ledger.store.RequestClarification(ctx, ports.ledger.lease, operationID, introduction, questions, preflight)
	return round, portError(err)
}

func (ports turnPorts) ResolveClarification(ctx context.Context, operationID, roundID string, resolutions []collaboration.Resolution) error {
	return portError(ports.ledger.store.ResolveClarification(ctx, ports.ledger.lease, operationID, roundID, resolutions))
}

func (ports turnPorts) AssessHumanInput(ctx context.Context, operationID string, assessments []collaboration.Assessment) error {
	return portError(ports.ledger.store.AssessHumanInput(ctx, ports.ledger.lease, operationID, assessments))
}
