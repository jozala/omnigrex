package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

type jobInsert struct {
	queue          string
	kind           string
	payload        json.RawMessage
	priority       int
	maxAttempts    int
	idempotencyKey string
	scope          jobInsertScope
}

// jobInsertScope is the platform scope of a job: Participant, Session, and
// Turn execution, each requiring its parent.
type jobInsertScope struct {
	agentParticipantID string
	agentSessionID     string
	agentTurnID        string
	executionEpoch     int64
}

const jobInsertSQL = `
INSERT INTO jobs (
    id, queue, kind, payload, status, priority, available_at, max_attempts,
    idempotency_key, agent_participant_id, agent_session_id, agent_turn_id, execution_epoch
)
VALUES ($1, $2, $3, $4, 'AVAILABLE', $5, clock_timestamp(), $6, $7, $8, $9, $10, $11)`

func insertJobTx(ctx context.Context, tx pgx.Tx, job jobInsert) (string, error) {
	job, err := validateJobInsert(job)
	if err != nil {
		return "", err
	}
	id, err := randomUUID()
	if err != nil {
		return "", err
	}
	if err := tx.QueryRow(ctx, jobInsertSQL+` RETURNING id::text`, jobInsertArgs(id, job)...).Scan(&id); err != nil {
		return "", err
	}
	return id, nil
}

func insertIdempotentJobTx(ctx context.Context, tx pgx.Tx, job jobInsert) (string, error) {
	job, err := validateJobInsert(job)
	if err != nil {
		return "", err
	}
	id, err := randomUUID()
	if err != nil {
		return "", err
	}
	err = tx.QueryRow(ctx, jobInsertSQL+` ON CONFLICT DO NOTHING RETURNING id::text`, jobInsertArgs(id, job)...).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	var matching bool
	err = tx.QueryRow(ctx, `
SELECT id::text,
       queue = $2
       AND kind = $3
       AND payload = $4::jsonb
       AND priority = $5
       AND max_attempts = $6
       AND enqueue_delay_microseconds = 0
       AND agent_participant_id IS NOT DISTINCT FROM $7::uuid
       AND agent_session_id IS NOT DISTINCT FROM $8::uuid
       AND agent_turn_id IS NOT DISTINCT FROM $9::uuid
       AND execution_epoch IS NOT DISTINCT FROM $10::bigint
       AND retention_generation_id IS NULL
FROM jobs
WHERE idempotency_key = $1`, job.idempotencyKey, job.queue, job.kind, job.payload,
		job.priority, job.maxAttempts, nullableString(job.scope.agentParticipantID),
		nullableString(job.scope.agentSessionID), nullableString(job.scope.agentTurnID),
		nullableEpoch(job.scope.executionEpoch)).Scan(&id, &matching)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !matching {
		return "", ErrJobIdempotencyConflict
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

func validateJobInsert(job jobInsert) (jobInsert, error) {
	if strings.TrimSpace(job.queue) == "" || strings.TrimSpace(job.kind) == "" {
		return jobInsert{}, errors.New("insert job: queue and kind are required")
	}
	if strings.TrimSpace(job.idempotencyKey) == "" {
		return jobInsert{}, errors.New("insert job: idempotency key is required")
	}
	if job.maxAttempts <= 0 {
		return jobInsert{}, errors.New("insert job: max attempts must be positive")
	}
	if !json.Valid(job.payload) {
		return jobInsert{}, errors.New("insert job payload: not valid JSON")
	}
	for _, id := range []string{job.scope.agentParticipantID, job.scope.agentSessionID, job.scope.agentTurnID} {
		if id != "" && !validUUID(id) {
			return jobInsert{}, errors.New("insert job: identity is not a UUID")
		}
	}
	if job.scope.agentSessionID != "" && job.scope.agentParticipantID == "" ||
		job.scope.agentTurnID != "" && job.scope.agentSessionID == "" ||
		(job.scope.agentTurnID == "") != (job.scope.executionEpoch == 0) {
		return jobInsert{}, errors.New("insert job: scope hierarchy is incomplete")
	}
	return job, nil
}

func jobInsertArgs(id string, job jobInsert) []any {
	return []any{
		id, job.queue, job.kind, job.payload, job.priority, job.maxAttempts, job.idempotencyKey,
		nullableString(job.scope.agentParticipantID), nullableString(job.scope.agentSessionID),
		nullableString(job.scope.agentTurnID), nullableEpoch(job.scope.executionEpoch),
	}
}
