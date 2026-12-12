-- Fenced expired-execution recovery publishes its technical result through the
-- same checkpoint and result-ready job as a live execution. The checkpoint
-- keeps the original execution provenance and adds the recovery job whose
-- acknowledgment closed the last stop or mutation-reconciliation barrier.
ALTER TABLE agent_turn_results
    ADD COLUMN recovery_job_id uuid,
    ADD COLUMN recovery_job_kind text,
    ADD COLUMN recovery_job_attempt_number integer,
    ADD COLUMN recovery_job_lease_owner text,
    ADD COLUMN recovery_job_lease_token uuid;
ALTER TABLE agent_turn_results ADD CONSTRAINT agent_turn_results_recovery_shape_check CHECK (
    (recovery_job_id IS NULL AND recovery_job_kind IS NULL AND recovery_job_attempt_number IS NULL
        AND recovery_job_lease_owner IS NULL AND recovery_job_lease_token IS NULL)
    OR (recovery_job_id IS NOT NULL
        AND recovery_job_kind IN ('STOP_STALE_RUNTIME', 'RECONCILE_AGENT_TURN_MUTATIONS')
        AND recovery_job_attempt_number > 0 AND recovery_job_lease_owner <> ''
        AND recovery_job_lease_token IS NOT NULL));
ALTER TABLE agent_turn_results ADD CONSTRAINT agent_turn_results_recovery_attempt_fk
    FOREIGN KEY (recovery_job_id, recovery_job_attempt_number) REFERENCES job_attempts(job_id, attempt_number);

-- The legacy result consumer applies the recovery policy of a recovered
-- result as a RECOVERY settlement under the result-ready job's delivery
-- lease, so a RECOVERY settlement may now carry delivery provenance. Recovery
-- settlements recorded before this migration were applied by the
-- acknowledging recovery job and carry none.
ALTER TABLE agent_turn_settlements DROP CONSTRAINT agent_turn_settlements_result_delivery_shape_check;
ALTER TABLE agent_turn_settlements ADD CONSTRAINT agent_turn_settlements_result_delivery_shape_check CHECK (
    (result_job_id IS NULL AND result_job_attempt_number IS NULL
        AND result_job_lease_owner IS NULL AND result_job_lease_token IS NULL)
    OR (authority IN ('LIVE', 'RECOVERY') AND result_job_id IS NOT NULL AND result_job_attempt_number > 0
        AND result_job_lease_owner <> '' AND result_job_lease_token IS NOT NULL));

-- From now on a RECOVERY settlement of a stop or mutation-reconciliation
-- recovery is written only by the result consumer, so it must carry its
-- result-ready job. Terminal corroboration keeps writing its RECOVERY
-- settlements under the verification job. NOT VALID keeps the historical
-- recovery settlements applied by the acknowledging recovery job, which carry
-- none, while every new or updated row is checked.
ALTER TABLE agent_turn_settlements ADD CONSTRAINT agent_turn_settlements_recovery_result_job_check
    CHECK (authority <> 'RECOVERY'
        OR recovery_job_kind NOT IN ('STOP_STALE_RUNTIME', 'RECONCILE_AGENT_TURN_MUTATIONS')
        OR result_job_id IS NOT NULL) NOT VALID;
