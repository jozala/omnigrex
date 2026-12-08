-- Neutral Turn requests are submitted by a coordinator under its own stable
-- request identity and admitted into an Agent Session. Phase-one persistence
-- stays Workflow-keyed: the admitted Turn is an ordinary agent_turns row bound
-- to its owner's Workflow Attempt, and the request row records the canonical
-- request beside it. Legacy preparation admits Turns without a request row.
CREATE TABLE agent_turn_requests (
    id text PRIMARY KEY CHECK (id <> '' AND octet_length(id) <= 256),
    agent_turn_id uuid NOT NULL UNIQUE REFERENCES agent_turns(id),
    agent_session_id uuid NOT NULL REFERENCES agent_sessions(id),
    route text NOT NULL CHECK (route <> ''),
    intent jsonb NOT NULL CHECK (jsonb_typeof(intent) = 'object'),
    capabilities jsonb NOT NULL CHECK (jsonb_typeof(capabilities) = 'array'),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    accepted_at timestamp with time zone NOT NULL DEFAULT clock_timestamp(),
    -- A cancellation request is recorded once; it is not proof that the
    -- execution stopped.
    cancellation_requested_at timestamp with time zone
);

-- A neutral request cancelled before its execution was claimed publishes
-- its cancelled technical result without any execution. Its checkpoint has
-- no execution provenance; every other checkpoint, and every checkpoint on
-- the legacy route, keeps all of it.
ALTER TABLE agent_turn_results
    ALTER COLUMN execution_job_id DROP NOT NULL,
    ALTER COLUMN execution_job_attempt_number DROP NOT NULL,
    ALTER COLUMN execution_job_lease_owner DROP NOT NULL,
    ALTER COLUMN execution_job_lease_token DROP NOT NULL,
    ALTER COLUMN execution_owner_id DROP NOT NULL,
    ALTER COLUMN execution_owner_token_sha256 DROP NOT NULL;
ALTER TABLE agent_turn_results ADD CONSTRAINT agent_turn_results_execution_shape_check CHECK (
    (execution_job_id IS NOT NULL AND execution_job_attempt_number IS NOT NULL
        AND execution_job_lease_owner IS NOT NULL AND execution_job_lease_token IS NOT NULL
        AND execution_owner_id IS NOT NULL AND execution_owner_token_sha256 IS NOT NULL)
    OR (execution_job_id IS NULL AND execution_job_attempt_number IS NULL
        AND execution_job_lease_owner IS NULL AND execution_job_lease_token IS NULL
        AND execution_owner_id IS NULL AND execution_owner_token_sha256 IS NULL
        AND recovery_job_id IS NULL
        AND COALESCE(technical->>'prompt_error', '') = 'CANCELLATION'
        AND route <> 'LEGACY_WORKFLOW'));

-- Every consumption of a result, on every route, is acknowledged under the
-- delivery lease of its result-ready job with one consumption receipt. The
-- legacy consumer records its receipt in the transaction that commits its
-- settlement, corroboration hand-off, or recovery policy. Results consumed
-- before this migration have no receipt.
CREATE TABLE agent_turn_result_receipts (
    result_job_id uuid PRIMARY KEY,
    agent_turn_id uuid NOT NULL,
    execution_epoch bigint NOT NULL,
    receipt_id text NOT NULL CHECK (receipt_id <> '' AND octet_length(receipt_id) <= 256),
    result_job_attempt_number integer NOT NULL CHECK (result_job_attempt_number > 0),
    consumed_at timestamp with time zone NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (agent_turn_id, execution_epoch, result_job_id)
        REFERENCES agent_turn_results(agent_turn_id, execution_epoch, result_job_id),
    FOREIGN KEY (result_job_id, result_job_attempt_number) REFERENCES job_attempts(job_id, attempt_number)
);

-- A recovered result consumed on a non-legacy route settles its recovery
-- without any Workflow policy. Legacy Turns never settle that way.
ALTER TABLE agent_turns DROP CONSTRAINT agent_turns_recovery_continuation_check;
ALTER TABLE agent_turns ADD CONSTRAINT agent_turns_recovery_continuation_check CHECK
    (recovery_continuation IN ('PENDING_INFRASTRUCTURE_FAILURE', 'INFRASTRUCTURE_FAILURE_APPLIED',
                               'MUTATION_RECONCILIATION_HANDOFF_APPLIED', 'WORKFLOW_DEFINITION_HANDOFF_APPLIED',
                               'TERMINAL_CORROBORATION_PENDING', 'TERMINAL_CORROBORATION_APPLIED',
                               'CLOSURE_CANCELLED', 'RESULT_CONSUMED'));
ALTER TABLE agent_turns ADD CONSTRAINT agent_turns_result_consumed_route_check CHECK
    (recovery_continuation IS DISTINCT FROM 'RESULT_CONSUMED'
        OR result_route IS NOT NULL AND result_route <> 'LEGACY_WORKFLOW');
