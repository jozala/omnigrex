-- M7 slice S10 (M7-Q66): a github_checks activation on the default branch evaluates the default branch's head that its
-- provider reads once the activation has started, not the Change Proposal head its trigger carried. checks_provider_head
-- marks such an evaluation, whose checks_head is empty until that read; every other evaluation keeps a non-empty head.
ALTER TABLE public.coordinator_activations
    ADD COLUMN checks_provider_head boolean NOT NULL DEFAULT false,
    DROP CONSTRAINT coordinator_activations_checks_check;

ALTER TABLE public.coordinator_activations ADD CONSTRAINT coordinator_activations_checks_check CHECK (
    ((checks_head IS NULL) AND (checks_started IS NULL) AND (checks_deadline IS NULL) AND (checks_next_poll IS NULL)
        AND (checks_claimed_until IS NULL) AND (checks_state IS NULL) AND (NOT checks_provider_head))
    OR (((checks_head <> ''::text) OR checks_provider_head) AND (checks_started IS NOT NULL) AND (checks_deadline IS NOT NULL)
        AND (checks_started <= checks_deadline) AND (participant_id IS NULL) AND (turn_request_id IS NULL)
        AND (capabilities IS NULL) AND (NOT settling)));
