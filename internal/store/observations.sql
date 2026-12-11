-- Eligible means due and durably unleased, independently of execution capacity.
-- Keep domain predicates aligned with acquisition and recovery readers. All
-- ages use this statement's single observation time.
WITH due_jobs AS MATERIALIZED (
    SELECT * FROM jobs
    WHERE status = 'AVAILABLE' AND available_at <= statement_timestamp()
      AND attempt_count < max_attempts
      AND ((queue = 'agent-turns' AND kind = 'RUN_AGENT_TURN')
        OR (queue = 'agent-turn-recovery' AND kind IN ('STOP_STALE_RUNTIME', 'RECONCILE_AGENT_TURN_MUTATIONS')))
), pending AS (
    SELECT 'execution' AS category, job.available_at AS available_at
    FROM due_jobs job
    JOIN agent_turns turn ON turn.id = job.agent_turn_id AND turn.execution_epoch = job.execution_epoch
    JOIN agent_participants participant ON participant.id = job.agent_participant_id
    JOIN agent_sessions session ON session.id = job.agent_session_id AND session.agent_participant_id = participant.id
    WHERE job.kind = 'RUN_AGENT_TURN'
      AND participant.state_deleted_at IS NULL AND session.control_owner = 'AUTOMATION'
      AND session.status IN ('ACTIVE', 'CREATING')
      AND turn.active AND turn.status IN ('QUEUED', 'STARTING')
      AND turn.agent_session_id = session.id
      AND turn.control_revision = session.control_revision
      AND job.max_attempts = 1
      AND jsonb_typeof(job.payload) = 'object'
      AND job.payload - ARRAY['agent_turn_id', 'agent_session_id', 'execution_epoch', 'control_revision']::text[] = '{}'::jsonb
      AND job.payload->>'agent_turn_id' = turn.id::text
      AND job.payload->>'agent_session_id' = session.id::text
      AND job.payload->'execution_epoch' = to_jsonb(turn.execution_epoch)
      AND job.payload->'control_revision' = to_jsonb(session.control_revision)
      AND turn.owner_id IS NULL AND turn.owner_token IS NULL AND turn.lease_expires_at IS NULL
    UNION ALL
    SELECT CASE job.kind WHEN 'STOP_STALE_RUNTIME' THEN 'runtime_cleanup' ELSE 'mutation_recovery' END,
           job.available_at
    FROM due_jobs job
    JOIN agent_turns turn ON turn.id = job.agent_turn_id AND turn.execution_epoch = job.execution_epoch
    WHERE job.kind IN ('STOP_STALE_RUNTIME', 'RECONCILE_AGENT_TURN_MUTATIONS')
      AND NOT turn.active AND turn.status IN ('INTERRUPTED', 'RECONCILING')
      AND turn.recovery_started_at IS NOT NULL AND turn.recovery_settled_at IS NULL
      AND ((job.kind = 'STOP_STALE_RUNTIME' AND turn.stop_runtime_job_id = job.id)
        OR (job.kind = 'RECONCILE_AGENT_TURN_MUTATIONS' AND turn.reconcile_mutations_job_id = job.id
            AND turn.runtime_stopped_at IS NOT NULL
            AND EXISTS (SELECT 1 FROM jobs stop WHERE stop.id = turn.stop_runtime_job_id AND stop.status = 'SUCCEEDED')))
    UNION ALL
    SELECT 'webhooks', COALESCE(delivery.retry_at, delivery.received_at)
    FROM webhook_deliveries delivery
    WHERE delivery.status = 'PENDING' AND delivery.attempt_count < delivery.max_attempts
      AND (delivery.retry_at IS NULL OR delivery.retry_at <= statement_timestamp())
    UNION ALL
    -- Published Turn results awaiting the configurable coordinator's
    -- consumption on its result route (coordinator.ResultRoute), as
    -- ClaimResult selects them.
    SELECT 'coordinator_results', job.available_at
    FROM jobs job
    WHERE job.queue = 'agent-turn-results' AND job.kind = 'CONSUME_AGENT_TURN_RESULT'
      AND job.payload->>'route' = 'CONFIGURABLE_COORDINATOR'
      AND job.status = 'AVAILABLE' AND job.available_at <= statement_timestamp()
      AND job.attempt_count < job.max_attempts
    UNION ALL
    -- The effects the coordinator's effect worker would run now, by the
    -- rule of DueEffects: the next PENDING effect of its lane, due and
    -- unclaimed, behind no PENDING effect and no FAILED effect that blocks
    -- its active Attempt, and no stop of a Turn whose submission is claimed.
    SELECT 'coordinator_effects', COALESCE(effect.not_before, effect.queued_at)
    FROM coordinator_effects effect
    WHERE effect.state = 'PENDING'
      AND (effect.not_before IS NULL OR effect.not_before <= statement_timestamp())
      AND (effect.claimed_until IS NULL OR effect.claimed_until <= statement_timestamp())
      AND NOT EXISTS (
          SELECT 1 FROM coordinator_effects earlier
          WHERE earlier.work_item_id = effect.work_item_id AND earlier."position" < effect."position"
            AND (earlier.kind = 'stop_turn') = (effect.kind = 'stop_turn')
            AND (earlier.state = 'PENDING' OR earlier.state = 'FAILED' AND earlier.kind <> 'stop_turn' AND NOT earlier.ignore_failure AND EXISTS (
                SELECT 1 FROM coordinator_attempts attempt
                WHERE attempt.work_item_id = earlier.work_item_id AND attempt.number = earlier.attempt_number AND attempt.state = 'ACTIVE'
            ))
      )
      AND NOT (effect.kind = 'stop_turn' AND EXISTS (
          SELECT 1 FROM coordinator_effects submission
          WHERE submission.work_item_id = effect.work_item_id AND submission.attempt_number = effect.attempt_number
            AND submission.activation_id = effect.activation_id AND submission.kind = 'submit_turn'
            AND submission.state = 'PENDING' AND submission.claimed_until > statement_timestamp()
      ))
)
SELECT 'active' AS family, '' AS label, count(*) AS count, 0::double precision AS age FROM agent_turns
WHERE status IN ('STARTING', 'RUNNING', 'CANCELLING', 'SETTLING', 'RECONCILING')
UNION ALL
SELECT 'pending', category, count(*),
       GREATEST(0, extract(epoch FROM statement_timestamp() - min(available_at)))::double precision
FROM pending GROUP BY category
UNION ALL
-- No durable first-UNKNOWN timestamp exists. Use the stable start/admission time
-- as a conservative upper bound, not updated_at which changes during retries.
SELECT 'mutation', '', count(*),
       COALESCE(GREATEST(0, extract(epoch FROM statement_timestamp() - min(COALESCE(started_at, admitted_at)))), 0)::double precision
FROM tool_invocations WHERE kind = 'MUTATION' AND state IN ('UNKNOWN', 'RECONCILING')
UNION ALL
-- The latest Attempt of each configurable coordinator Work Item, by state.
-- Both keys descend, so a backward scan of the primary key supplies the order.
SELECT 'attempt', latest.state, count(*), 0::double precision
FROM (
    SELECT DISTINCT ON (attempt.work_item_id) attempt.state
    FROM coordinator_attempts attempt
    ORDER BY attempt.work_item_id DESC, attempt.number DESC
) latest
GROUP BY latest.state;
