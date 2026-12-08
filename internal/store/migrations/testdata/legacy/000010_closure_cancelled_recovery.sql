-- Issue closure retires a pending expired-execution recovery with its recorded
-- stop and mutation proofs and without a business reduction.
ALTER TABLE agent_turns DROP CONSTRAINT agent_turns_recovery_continuation_check;
ALTER TABLE agent_turns ADD CONSTRAINT agent_turns_recovery_continuation_check CHECK
    (recovery_continuation IN ('PENDING_INFRASTRUCTURE_FAILURE', 'INFRASTRUCTURE_FAILURE_APPLIED',
                               'MUTATION_RECONCILIATION_HANDOFF_APPLIED', 'WORKFLOW_DEFINITION_HANDOFF_APPLIED',
                               'TERMINAL_CORROBORATION_PENDING', 'TERMINAL_CORROBORATION_APPLIED',
                               'CLOSURE_CANCELLED'));
