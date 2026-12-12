-- Live Agent Turn results are published as an immutable technical checkpoint
-- with a result-ready job, then consumed by the registered result consumer
-- under that job's own delivery lease.

-- The registered result route is bound to the admitted Turn intent. Turns
-- admitted before this migration have no route; startup route validation
-- refuses any of them that are still active, so deployment requires the
-- manual quiescence cutover instead of a compatibility path.
ALTER TABLE agent_turns ADD COLUMN result_route text;
ALTER TABLE agent_turns ADD CONSTRAINT agent_turns_result_route_check CHECK (result_route <> '');
-- Every Turn admitted from now on carries its route while it is active. The
-- check is NOT VALID so pre-change rows are not rewritten; it still applies to
-- every new or updated row, and settled pre-change Turns are inactive.
ALTER TABLE agent_turns ADD CONSTRAINT agent_turns_active_result_route_check
    CHECK (result_route IS NOT NULL OR NOT active) NOT VALID;

-- One immutable technical result per Turn/epoch. The execution provenance is
-- retained for audit and settlement provenance; the owner token is only hashed.
CREATE TABLE agent_turn_results (
    agent_turn_id uuid NOT NULL,
    execution_epoch bigint NOT NULL CHECK (execution_epoch > 0),
    workflow_id uuid NOT NULL REFERENCES workflows(id),
    route text NOT NULL CHECK (route <> ''),
    result_job_id uuid NOT NULL REFERENCES jobs(id),
    execution_job_id uuid NOT NULL,
    execution_job_attempt_number integer NOT NULL CHECK (execution_job_attempt_number > 0),
    execution_job_lease_owner text NOT NULL CHECK (execution_job_lease_owner <> ''),
    execution_job_lease_token uuid NOT NULL,
    execution_owner_id text NOT NULL CHECK (execution_owner_id <> ''),
    execution_owner_token_sha256 bytea NOT NULL CHECK (octet_length(execution_owner_token_sha256) = 32),
    technical jsonb NOT NULL CHECK (jsonb_typeof(technical) = 'object'),
    digest bytea NOT NULL CHECK (octet_length(digest) = 32),
    published_at timestamp with time zone NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (agent_turn_id, execution_epoch),
    UNIQUE (result_job_id),
    UNIQUE (agent_turn_id, execution_epoch, result_job_id),
    UNIQUE (execution_job_id),
    FOREIGN KEY (agent_turn_id, execution_epoch) REFERENCES agent_turns(id, execution_epoch),
    FOREIGN KEY (execution_job_id, execution_job_attempt_number) REFERENCES job_attempts(job_id, attempt_number)
);

CREATE INDEX agent_turn_results_workflow_idx ON agent_turn_results (workflow_id);

-- A live settlement is applied by the result consumer under the delivery
-- lease of the result-ready job; the execution columns keep the original
-- source provenance. Settlements recorded before this migration were applied
-- by the execution worker and carry no delivery provenance.
ALTER TABLE agent_turn_settlements
    ADD COLUMN result_job_id uuid,
    ADD COLUMN result_job_attempt_number integer,
    ADD COLUMN result_job_lease_owner text,
    ADD COLUMN result_job_lease_token uuid;
ALTER TABLE agent_turn_settlements ADD CONSTRAINT agent_turn_settlements_result_delivery_shape_check CHECK (
    (result_job_id IS NULL AND result_job_attempt_number IS NULL
        AND result_job_lease_owner IS NULL AND result_job_lease_token IS NULL)
    OR (authority = 'LIVE' AND result_job_id IS NOT NULL AND result_job_attempt_number > 0
        AND result_job_lease_owner <> '' AND result_job_lease_token IS NOT NULL));
ALTER TABLE agent_turn_settlements ADD CONSTRAINT agent_turn_settlements_live_delivery_check
    CHECK (authority <> 'LIVE' OR result_job_id IS NOT NULL) NOT VALID;
ALTER TABLE agent_turn_settlements ADD CONSTRAINT agent_turn_settlements_result_fk
    FOREIGN KEY (agent_turn_id, execution_epoch, result_job_id)
    REFERENCES agent_turn_results(agent_turn_id, execution_epoch, result_job_id);
ALTER TABLE agent_turn_settlements ADD CONSTRAINT agent_turn_settlements_result_attempt_fk
    FOREIGN KEY (result_job_id, result_job_attempt_number) REFERENCES job_attempts(job_id, attempt_number);
CREATE UNIQUE INDEX agent_turn_settlements_result_job_idx ON agent_turn_settlements (result_job_id)
    WHERE result_job_id IS NOT NULL;

-- A live corroboration hand-off is the consumer's receipt for the result and
-- is bound to its checkpoint. Recovered corroboration has no live result.
ALTER TABLE agent_turn_corroborations ADD COLUMN result_job_id uuid;
ALTER TABLE agent_turn_corroborations ADD CONSTRAINT agent_turn_corroborations_result_fk
    FOREIGN KEY (agent_turn_id, execution_epoch, result_job_id)
    REFERENCES agent_turn_results(agent_turn_id, execution_epoch, result_job_id);
CREATE UNIQUE INDEX agent_turn_corroborations_result_job_idx ON agent_turn_corroborations (result_job_id)
    WHERE result_job_id IS NOT NULL;
