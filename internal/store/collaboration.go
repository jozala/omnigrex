package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// ErrCollaborationNotOpen means the owner has no Work Item collaboration.
var ErrCollaborationNotOpen = errors.New("work item collaboration is not open for the owner")

var _ webhook.CollaborationStore = (*Store)(nil)

// WorkItemIssue is the exact GitHub Issue that an owner's collaboration
// channel is bound to.
type WorkItemIssue struct {
	RepositoryID, IssueID, IssueNumber int64
}

// OpenWorkItemCollaboration binds the owner's collaboration to its Issue.
// Opening it again for the same Issue is a no-op. Another Issue for the
// owner, or an Issue whose collaboration already belongs to another owner,
// conflicts with ErrParticipantConfigurationConflict; an owner ID already
// used under another kind is ErrInvalidOwner. The database keeps one
// collaboration per (repository, Issue) and per owner ID, so concurrent
// openings by different owners yield exactly one owner.
func (s *Store) OpenWorkItemCollaboration(ctx context.Context, owner Owner, issue WorkItemIssue) error {
	if !owner.Valid() {
		return ErrInvalidOwner
	}
	if issue.RepositoryID <= 0 || issue.IssueID <= 0 || issue.IssueNumber <= 0 {
		return collaboration.ErrInvalid
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Work Item collaboration opening: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockOwnerTx(ctx, tx, owner); err != nil {
		return err
	}
	var existing WorkItemIssue
	err = tx.QueryRow(ctx, `
SELECT repository_id, issue_id, issue_number FROM work_item_collaboration
WHERE owner_kind = $1 AND owner_id = $2`, owner.Kind, owner.ID).Scan(&existing.RepositoryID, &existing.IssueID, &existing.IssueNumber)
	if err == nil {
		if existing != issue {
			return ErrParticipantConfigurationConflict
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read Work Item collaboration: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO work_item_collaboration (owner_kind, owner_id, repository_id, issue_id, issue_number)
VALUES ($1, $2, $3, $4, $5)`, owner.Kind, owner.ID, issue.RepositoryID, issue.IssueID, issue.IssueNumber); err != nil {
		var postgresError *pgconn.PgError
		if errors.As(err, &postgresError) && postgresError.Code == "23505" && postgresError.ConstraintName == "work_item_collaboration_issue_idx" {
			return ErrParticipantConfigurationConflict
		}
		return fmt.Errorf("open Work Item collaboration: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Work Item collaboration opening: %w", err)
	}
	return nil
}

// GetCollaboration reads the owner's committed collaboration state.
func (s *Store) GetCollaboration(ctx context.Context, ownerID string) (collaboration.State, error) {
	return s.readCollaboration(ctx, ownerID)
}

// readCollaborationTx locks and reads the owner's collaboration. Turn-fenced
// callers lock it after the Participant, Session, and Turn; other callers
// lock it before any Turn. An owner without collaboration has empty state.
func readCollaborationTx(ctx context.Context, tx pgx.Tx, ownerID string) (collaboration.State, error) {
	var state collaboration.State
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id = $1 FOR UPDATE`, ownerID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(raw, &state)
	return state, err
}

// saveCollaborationTx writes the owner's collaboration, which must be open.
func saveCollaborationTx(ctx context.Context, tx pgx.Tx, ownerID string, state collaboration.State) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	saved, err := tx.Exec(ctx, `UPDATE work_item_collaboration SET state = $2, updated_at = clock_timestamp() WHERE owner_id = $1`, ownerID, raw)
	if err != nil {
		return err
	}
	if saved.RowsAffected() != 1 {
		return ErrCollaborationNotOpen
	}
	return nil
}

// readCollaboration reads the owner's committed collaboration without a lock.
func (s *Store) readCollaboration(ctx context.Context, ownerID string) (collaboration.State, error) {
	var state collaboration.State
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id = $1`, ownerID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(raw, &state)
	return state, err
}

// RetireCollaborationRounds retires every clarification round of the
// owner's collaboration (collaboration.State.Retire). An owner without
// collaboration, or whose rounds are all retired, changes nothing.
func (s *Store) RetireCollaborationRounds(ctx context.Context, ownerID string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	state, err := readCollaborationTx(ctx, tx, ownerID)
	if err != nil {
		return err
	}
	if !state.Retire() {
		return tx.Commit(ctx)
	}
	if err := saveCollaborationTx(ctx, tx, ownerID, state); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// updateCollaboration applies one change to the owner's open collaboration
// in its own transaction.
func (s *Store) updateCollaboration(ctx context.Context, ownerID string, change func(*collaboration.State) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	state, err := readCollaborationTx(ctx, tx, ownerID)
	if err != nil {
		return err
	}
	if err := change(&state); err != nil {
		return err
	}
	if err := saveCollaborationTx(ctx, tx, ownerID, state); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PrepareCollaboration freezes the human input batch of one Turn of the
// owner's Participant, before its prompt is rendered, and returns the
// bounded collaboration projection for the prompt. Input admitted for the
// owner without a Participant is delivered to the first Turn that prepares,
// and an infrastructure retry named by lineage is given the batch delivered
// to the Turns of the requests it retries (collaboration.State.Prepare).
// Preparing the same Turn again returns
// its projection with the counts frozen by the first preparation.
func (s *Store) PrepareCollaboration(ctx context.Context, owner Owner, participantID, turnID string, lineage ...string) (map[string]json.RawMessage, error) {
	if !owner.Valid() || !validUUID(participantID) || !validUUID(turnID) {
		return nil, collaboration.ErrInvalid
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("begin collaboration preparation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var bound bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turns AS turn
    JOIN agent_sessions AS session ON session.id = turn.agent_session_id
    JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
    WHERE turn.id = $1 AND participant.id = $2 AND participant.owner_kind = $3 AND participant.owner_id = $4
)`, turnID, participantID, owner.Kind, owner.ID).Scan(&bound); err != nil {
		return nil, fmt.Errorf("verify collaboration preparation Turn: %w", err)
	}
	if !bound {
		return nil, collaboration.ErrInvalid
	}
	state, err := readCollaborationTx(ctx, tx, owner.ID)
	if err != nil {
		return nil, err
	}
	for i := range state.Inputs {
		if state.Inputs[i].ParticipantID == "" && state.Inputs[i].Route == owner.ID {
			state.Inputs[i].ParticipantID = participantID
		}
	}
	state.Prepare(participantID, turnID, lineage...)
	projection := state.Project(participantID, turnID)
	var manifest collaboration.Projection
	if err := json.Unmarshal(projection["collaboration_projection"], &manifest); err != nil {
		return nil, err
	}
	for i := range state.Preparations {
		prepared := &state.Preparations[i]
		if prepared.TurnID != turnID || prepared.ParticipantID != participantID {
			continue
		}
		if prepared.Counts == nil {
			prepared.Counts = manifest.Counts
		}
		manifest.Counts = prepared.Counts
	}
	if projection["collaboration_projection"], err = json.Marshal(manifest); err != nil {
		return nil, err
	}
	if err := saveCollaborationTx(ctx, tx, owner.ID, state); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit collaboration preparation: %w", err)
	}
	return projection, nil
}

// RequestClarification reserves domain identities before any human-visible effect.
// Its exact live Turn fence and operation ledger make retry after a lost response safe.
// preflight must be side-effect-free. It runs after authoritative validation on
// the complete round, but before saving identities/references or committing.
func (s *Store) RequestClarification(ctx context.Context, lease AgentTurnLease, operation string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	var round collaboration.Round
	var rejection *collaboration.RequestValidationError
	err := s.withLockedAgentTurnLease(ctx, lease, "reserve clarification", func(tx pgx.Tx, turn lockedTurn) error {
		if !turn.MutationAdmissionOpen || turn.Status != AgentTurnRunning {
			return ErrMutationAdmissionClosed
		}
		var mutationID, head string
		var request []byte
		if err := tx.QueryRow(ctx, `SELECT id::text,COALESCE(expected_sha,''),request FROM tool_invocations WHERE agent_turn_id=$1 AND execution_epoch=$2 AND tool_name='request_clarification' AND id=$3 AND state='IN_FLIGHT'`, turn.ID, turn.ExecutionEpoch, operation).Scan(&mutationID, &head, &request); err != nil {
			return err
		}
		state, err := readCollaborationTx(ctx, tx, turn.owner.ID)
		if err != nil {
			return err
		}
		var intent struct {
			Questions []collaboration.Question `json:"questions"`
		}
		if err = json.Unmarshal(request, &intent); err != nil {
			return err
		}
		// Nil and empty Go slices represent the same empty request; compare
		// exact entries, not slice allocation. Bodies and order remain exact.
		if !slices.Equal(intent.Questions, questions) {
			return ErrMutationOperationConflict
		}
		for _, prior := range state.RequestRejections {
			if prior.OperationID == operation && prior.ParticipantID == turn.AgentParticipantID && prior.TurnID == turn.ID && prior.ExecutionEpoch == turn.ExecutionEpoch {
				copy := prior.Validation
				rejection = &copy
				return nil
			}
		}
		id := "R" + mutationID
		for _, r := range state.Rounds {
			if r.ID == id {
				round = r
				return nil
			}
		}
		// A proven failed POST must not strand later clarification after explicit
		// recovery. Unknown effects remain fenced until artifact reconciliation.
		for _, prior := range state.Rounds {
			if prior.Published || prior.PublicationFailed {
				continue
			}
			var failed bool
			if err = tx.QueryRow(ctx, `SELECT state='FAILED' FROM tool_invocations WHERE id=$1`, strings.TrimPrefix(prior.ID, "R")).Scan(&failed); err != nil {
				return err
			}
			if failed {
				if err = state.FailPublication(prior.ID); err != nil {
					return err
				}
			}
		}
		unsettled := false
		for _, prior := range state.Rounds {
			if !prior.Published && !prior.PublicationFailed {
				unsettled = true
			}
		}
		var args struct {
			Introduction string `json:"introduction"`
		}
		if err = json.Unmarshal(request, &args); err != nil {
			return err
		}
		if unsettled {
			err = &collaboration.RequestValidationError{Code: "earlier_publication_unsettled"}
		} else if len(questions) > maximumClarificationQuestions {
			err = &collaboration.RequestValidationError{Code: "question_limit_exceeded"}
		} else {
			round, err = state.Request(id, turn.AgentParticipantID, turn.ID, head, questions)
		}
		if err != nil {
			if !errors.As(err, &rejection) {
				return err
			}
			state.RequestRejections = append(state.RequestRejections, collaboration.RequestRejection{OperationID: operation, ParticipantID: turn.AgentParticipantID, TurnID: turn.ID, ExecutionEpoch: turn.ExecutionEpoch, Validation: *rejection})
			return saveCollaborationTx(ctx, tx, turn.owner.ID, state)
		}
		for i := range state.Rounds {
			if state.Rounds[i].ID == round.ID {
				state.Rounds[i].Introduction = args.Introduction
				round = state.Rounds[i]
			}
		}
		if preflight != nil {
			if err = preflight(round); err != nil {
				return err
			}
		}
		return saveCollaborationTx(ctx, tx, turn.owner.ID, state)
	})
	// Never turn an ambiguous transaction acknowledgment into definite rejection.
	if err != nil {
		return collaboration.Round{}, err
	}
	if rejection != nil {
		return collaboration.Round{}, rejection
	}
	return round, nil
}

// GetRequestRejection reads committed, exact-operation non-publication evidence.
func (s *Store) GetRequestRejection(ctx context.Context, ownerID, participant, turn string, epoch int64, operation string) (*collaboration.RequestValidationError, error) {
	state, err := s.readCollaboration(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	for _, r := range state.RequestRejections {
		if r.OperationID == operation && r.ParticipantID == participant && r.TurnID == turn && r.ExecutionEpoch == epoch {
			copy := r.Validation
			return &copy, nil
		}
	}
	return nil, nil
}

// ConfirmClarificationPublication is called only after the adapter has verified
// the exact operation-marked artifact, including during mutation recovery.
func (s *Store) ConfirmClarificationPublication(ctx context.Context, ownerID, roundID string, source collaboration.Source) error {
	return s.updateCollaboration(ctx, ownerID, func(state *collaboration.State) error {
		return state.Publish(roundID, source)
	})
}

func (s *Store) GetClarificationRound(ctx context.Context, ownerID, roundID string) (collaboration.Round, error) {
	state, err := s.readCollaboration(ctx, ownerID)
	if err != nil {
		return collaboration.Round{}, err
	}
	for _, round := range state.Rounds {
		if round.ID == roundID {
			return round, nil
		}
	}
	return collaboration.Round{}, collaboration.ErrInvalid
}

// AdmitHumanInput implements webhook.CollaborationStore: the channel-neutral
// authorized ingestion of one human input into the owner's collaboration.
// The adapter verifies actor permission before calling. The owner accepts
// input while it has a Participant with retained state. Input addresses the
// Participant of the owner's latest Agent Turn; before any Turn, it waits
// for the first Turn that prepares.
func (s *Store) AdmitHumanInput(ctx context.Context, input webhook.HumanInput) (collaboration.Receipt, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return collaboration.Receipt{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var ownerKind string
	err = tx.QueryRow(ctx, `SELECT owner_kind FROM work_item_collaboration WHERE owner_id = $1 FOR UPDATE`, input.WorkItemID).Scan(&ownerKind)
	if errors.Is(err, pgx.ErrNoRows) {
		return collaboration.Receipt{}, ErrCollaborationNotOpen
	}
	if err != nil {
		return collaboration.Receipt{}, err
	}
	state, err := readCollaborationTx(ctx, tx, input.WorkItemID)
	if err != nil {
		return collaboration.Receipt{}, err
	}
	var active bool
	var participant string
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_participants WHERE owner_kind = $1 AND owner_id = $2 AND state_deleted_at IS NULL),
       COALESCE((
           SELECT participant.id::text FROM agent_turns AS turn
           JOIN agent_sessions AS session ON session.id = turn.agent_session_id
           JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
           WHERE participant.owner_kind = $1 AND participant.owner_id = $2 AND participant.state_deleted_at IS NULL
           ORDER BY turn.created_at DESC, turn.id DESC LIMIT 1), '')`, ownerKind, input.WorkItemID).Scan(&active, &participant); err != nil {
		return collaboration.Receipt{}, fmt.Errorf("route human input: %w", err)
	}
	receipt, err := acceptHumanInputTx(ctx, tx, &state, input, collaboration.Admission{Active: active, ParticipantID: participant, Route: input.WorkItemID})
	if err != nil {
		return collaboration.Receipt{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return collaboration.Receipt{}, err
	}
	return receipt, nil
}

// acceptHumanInputTx accepts input into the owner's collaboration state, read
// and locked in tx, by admission's lifecycle and routing, and saves it. The
// input's source and actor complete admission.
func acceptHumanInputTx(ctx context.Context, tx pgx.Tx, state *collaboration.State, input webhook.HumanInput, admission collaboration.Admission) (collaboration.Receipt, error) {
	id, err := randomUUID()
	if err != nil {
		return collaboration.Receipt{}, err
	}
	admission.SourceSequence, admission.Authorized = input.SourceSequence, input.Authorized
	admission.Actor, admission.Source, admission.At = input.Actor, input.Source, input.At
	receipt := state.Accept("A"+id, input.Command, admission)
	if err := saveCollaborationTx(ctx, tx, input.WorkItemID, *state); err != nil {
		return collaboration.Receipt{}, err
	}
	return receipt, nil
}

func (s *Store) ResolveClarification(ctx context.Context, lease AgentTurnLease, operation, round string, resolutions []collaboration.Resolution) error {
	var rejection *collaboration.ResolutionValidationError
	err := s.withLockedAgentTurnLease(ctx, lease, "resolve clarification", func(tx pgx.Tx, turn lockedTurn) error {
		if !turn.MutationAdmissionOpen || turn.Status != AgentTurnRunning {
			return ErrMutationAdmissionClosed
		}
		if !validUUID(operation) || len(resolutions) == 0 {
			return collaboration.ErrInvalid
		}
		// Bind to this live reservation's exact requested effect, not an agent label
		// or an interpretation from another invocation. Save origin and effect in
		// the same transaction so cancellation cannot leave a receipt without effect.
		var reserved []byte
		err := tx.QueryRow(ctx, `SELECT request FROM tool_invocations WHERE id=$1 AND agent_turn_id=$2 AND execution_epoch=$3 AND tool_name='resolve_clarification' AND state='IN_FLIGHT' AND external_service='omnigrex' AND external_resource_id=$4`, operation, turn.ID, turn.ExecutionEpoch, turn.owner.ID).Scan(&reserved)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMutationStateConflict
		}
		if err != nil {
			return err
		}
		var intent struct {
			RoundID     string                     `json:"round_id"`
			Resolutions []collaboration.Resolution `json:"resolutions"`
		}
		if err = json.Unmarshal(reserved, &intent); err != nil {
			return err
		}
		if intent.RoundID != round || !reflect.DeepEqual(intent.Resolutions, resolutions) {
			return ErrMutationOperationConflict
		}
		bound := append([]collaboration.Resolution(nil), resolutions...)
		for i := range bound {
			bound[i].OriginOperationID = operation
		}
		state, err := readCollaborationTx(ctx, tx, turn.owner.ID)
		if err != nil {
			return err
		}
		// A duplicate delivery of the same in-flight operation acknowledges its own
		// committed effect without appending or reinterpreting it a second time.
		for _, recorded := range state.Rounds {
			if recorded.ID == round && recorded.HasResolutionEffect(operation, resolutions) {
				return nil
			}
		}
		for _, prior := range state.ResolutionRejections {
			if prior.OperationID == operation && prior.ParticipantID == turn.AgentParticipantID {
				copy := prior.Validation
				rejection = &copy
				return nil
			}
		}
		if err = state.Resolve(round, turn.ID, bound); err != nil {
			if !errors.Is(err, collaboration.ErrInvalid) {
				return err
			}
			rejection = &collaboration.ResolutionValidationError{Code: "invalid_resolution"}
			var detail *collaboration.ResolutionValidationError
			if errors.As(err, &detail) {
				rejection = detail
			}
			state.ResolutionRejections = append(state.ResolutionRejections, collaboration.ResolutionRejection{OperationID: operation, ParticipantID: turn.AgentParticipantID, Validation: *rejection})
		}
		return saveCollaborationTx(ctx, tx, turn.owner.ID, state)
	})
	// An uncertain commit must never become a definite rejection.
	if err != nil {
		return err
	}
	if rejection != nil {
		return rejection
	}
	return nil
}

// GetResolutionRejection reads durable operation-specific non-application evidence.
func (s *Store) GetResolutionRejection(ctx context.Context, ownerID, participant, operation string) (*collaboration.ResolutionValidationError, error) {
	state, err := s.readCollaboration(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	for _, rejection := range state.ResolutionRejections {
		if rejection.OperationID == operation && rejection.ParticipantID == participant {
			copy := rejection.Validation
			return &copy, nil
		}
	}
	return nil, nil
}

// FindCollaborationWorkItem implements webhook.CollaborationStore: it
// resolves an exact Issue, never a Pull Request, to the owner whose
// collaboration is bound to it, without creating anything for human input.
func (s *Store) FindCollaborationWorkItem(ctx context.Context, repositoryID, issueID, issueNumber int64) (string, error) {
	var ownerID string
	err := s.pool.QueryRow(ctx, `
SELECT owner_id FROM work_item_collaboration
WHERE repository_id = $1 AND issue_id = $2 AND issue_number = $3`, repositoryID, issueID, issueNumber).Scan(&ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return ownerID, err
}

// GetCollaborationRecord reads immutable accepted contents without projecting an
// unbounded history into the prompt. Counts are frozen at Turn preparation.
func (s *Store) GetCollaborationRecord(ctx context.Context, ownerID, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return collaboration.RecordPage{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	raw, total, err := getCollaborationRecordTx(ctx, tx, ownerID, participant, turn, collection, index)
	if err != nil {
		return collaboration.RecordPage{}, err
	}
	return collaboration.PageRecord(raw, total, index, offset)
}

func getCollaborationRecordTx(ctx context.Context, tx pgx.Tx, ownerID, participant, turn, collection string, index int) (json.RawMessage, int, error) {
	var counts []byte
	err := tx.QueryRow(ctx, `
SELECT preparation->'counts' FROM work_item_collaboration AS collaboration,
    LATERAL jsonb_array_elements(collaboration.state->'preparations') AS preparation
WHERE collaboration.owner_id = $1 AND preparation->>'participant_id' = $2 AND preparation->>'turn_id' = $3`,
		ownerID, participant, turn).Scan(&counts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, collaboration.ErrInvalid
	}
	if err != nil {
		return nil, 0, err
	}
	var frozen map[string]int
	if err = json.Unmarshal(counts, &frozen); err != nil {
		return nil, 0, err
	}
	limit, ok := frozen[collection]
	if !ok || index < 0 || index >= limit {
		return nil, 0, collaboration.ErrInvalid
	}
	// Select just this record: repeatedly decoding and serializing the entire
	// aggregate for each chunk makes large discussions unnecessarily expensive.
	var raw []byte
	switch collection {
	case "human_input", "human_input_history":
		err = tx.QueryRow(ctx, `SELECT item - 'delivery_pending' FROM work_item_collaboration collaboration,
   LATERAL jsonb_array_elements(collaboration.state->'inputs') WITH ORDINALITY AS records(item,position)
   WHERE collaboration.owner_id=$1 AND item->>'participant_id'=$2 AND COALESCE(item->>'delivered_to','')<>''
   AND (($3='human_input' AND item->>'delivered_to'=$4) OR ($3='human_input_history' AND item->>'delivered_to'<>$4))
   ORDER BY position OFFSET $5 LIMIT 1`, ownerID, participant, collection, turn, index).Scan(&raw)
	case "assessment_history":
		err = tx.QueryRow(ctx, `SELECT state->'assessments'->$2::int FROM work_item_collaboration WHERE owner_id=$1`, ownerID, index).Scan(&raw)
	case "clarification_history":
		err = tx.QueryRow(ctx, `SELECT state->'rounds'->$2::int FROM work_item_collaboration WHERE owner_id=$1`, ownerID, index).Scan(&raw)
	default:
		return nil, 0, collaboration.ErrInvalid
	}
	if err != nil {
		return nil, 0, err
	}
	return raw, limit, nil
}

// recordCollaborationDeliveryTx admits coverage only from a successful read
// recorded under the live Turn fence. The read ledger is the durable
// progress log; duplicate, missing, failed, and noncanonical chunks cannot
// acknowledge an input. No aggregate rewrite is needed for partial reads.
func recordCollaborationDeliveryTx(ctx context.Context, tx pgx.Tx, turn lockedTurn, request, result json.RawMessage) error {
	var args struct {
		Collection string `json:"collection"`
		Index      int    `json:"index"`
		Offset     int    `json:"offset"`
	}
	if err := json.Unmarshal(request, &args); err != nil {
		return err
	}
	if args.Collection != "human_input" {
		return nil
	}
	raw, total, err := getCollaborationRecordTx(ctx, tx, turn.owner.ID, turn.AgentParticipantID, turn.ID, args.Collection, args.Index)
	if err != nil {
		return err
	}
	var input struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal(raw, &input); err != nil {
		return err
	}
	expected, err := collaboration.PageRecord(raw, total, args.Index, args.Offset)
	if err != nil {
		return err
	}
	var actual collaboration.RecordPage
	if err = json.Unmarshal(result, &actual); err != nil {
		return err
	}
	if !reflect.DeepEqual(expected, actual) {
		return collaboration.ErrInvalid
	}
	var chunks int
	length := utf8.RuneCount(raw)
	err = tx.QueryRow(ctx, `SELECT count(DISTINCT COALESCE((request->>'offset')::bigint,0))
 FROM tool_invocations WHERE agent_turn_id=$1 AND kind='READ' AND state='SUCCEEDED'
 AND tool_name='get_collaboration_record' AND request->>'collection'='human_input'
 AND COALESCE((request->>'index')::bigint,0)=$2 AND result->>'record_sha256'=$3
 AND COALESCE((request->>'offset')::bigint,0)>=0 AND COALESCE((request->>'offset')::bigint,0)<$4
 AND COALESCE((request->>'offset')::bigint,0)%$5=0`, turn.ID, args.Index, expected.RecordSHA256, length, collaboration.RecordChunkRunes).Scan(&chunks)
	if err != nil {
		return err
	}
	if chunks != (length+collaboration.RecordChunkRunes-1)/collaboration.RecordChunkRunes {
		return nil
	}
	state, err := readCollaborationTx(ctx, tx, turn.owner.ID)
	if err != nil {
		return err
	}
	for _, in := range state.Inputs {
		if in.ID == input.ID && !in.DeliveryPending {
			return nil
		}
	}
	if err = state.MarkDelivered(turn.AgentParticipantID, turn.ID, input.ID); err != nil {
		return err
	}
	return saveCollaborationTx(ctx, tx, turn.owner.ID, state)
}
