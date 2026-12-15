-- M6 slice P1 (decision 0092): the Stage output of a declaration and the plan revision.
--
-- A declaration records its Stage output as written, NULL for none, with its copy without the deployment's
-- credentials, NULL when the output held none (M6-Q5, LL3). A declaration of a revisioned kind, plan_published,
-- records its plan revision number in the Work Item, counted from 1, and the default-branch commit its Turn
-- investigated (M6-Q6); both are NULL for any other declaration.
ALTER TABLE public.coordinator_activations
    ADD COLUMN outcome_output text,
    ADD COLUMN outcome_output_redacted text,
    ADD COLUMN plan_revision integer,
    ADD COLUMN investigated_commit text;

ALTER TABLE public.coordinator_activations DROP CONSTRAINT coordinator_activations_declaration_check;

ALTER TABLE public.coordinator_activations ADD CONSTRAINT coordinator_activations_declaration_check CHECK (
    ((outcome IS NULL) AND (outcome_head IS NULL) AND (outcome_summary IS NULL) AND (outcome_summary_redacted IS NULL)
        AND (outcome_output IS NULL) AND (outcome_output_redacted IS NULL) AND (plan_revision IS NULL) AND (investigated_commit IS NULL)
        AND (outcome_operation IS NULL))
    OR ((outcome <> ''::text) AND (outcome_summary <> ''::text) AND (outcome_operation <> ''::text)
        AND ((outcome_output_redacted IS NULL) OR (outcome_output IS NOT NULL))));

ALTER TABLE public.coordinator_activations ADD CONSTRAINT coordinator_activations_plan_revision_check CHECK (
    ((plan_revision IS NULL) AND (investigated_commit IS NULL))
    OR ((plan_revision >= 1) AND (investigated_commit <> ''::text)));

CREATE UNIQUE INDEX coordinator_activations_plan_revision_idx ON public.coordinator_activations USING btree (work_item_id, plan_revision)
    WHERE (plan_revision IS NOT NULL);

-- A wait records the Stage output of the declaration that began it, '' for none, as it records the summary.
ALTER TABLE public.coordinator_waits
    ADD COLUMN outcome_output text DEFAULT ''::text NOT NULL,
    ADD COLUMN outcome_output_redacted text DEFAULT ''::text NOT NULL;

-- A wait is append-only: its declaration, its Stage output included, never changes, it is never deleted, and it
-- changes once, when its continuation starts with the answers delivered to it or when a Human Handoff closes it.
CREATE OR REPLACE FUNCTION public.reject_coordinator_wait_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.continuation_turn_request_id IS NOT NULL OR OLD.closed
        OR (NEW.work_item_id, NEW."position", NEW.activation_id, NEW.turn_request_id, NEW.agent_turn_id, NEW.outcome, NEW.outcome_summary, NEW.outcome_summary_redacted,
            NEW.outcome_output, NEW.outcome_output_redacted, NEW.outcome_operation)
            IS DISTINCT FROM (OLD.work_item_id, OLD."position", OLD.activation_id, OLD.turn_request_id, OLD.agent_turn_id, OLD.outcome, OLD.outcome_summary, OLD.outcome_summary_redacted,
            OLD.outcome_output, OLD.outcome_output_redacted, OLD.outcome_operation) THEN
        RAISE EXCEPTION 'coordinator_waits records change only once, when their continuation starts or they are closed';
    END IF;
    RETURN NEW;
END;
$$;
