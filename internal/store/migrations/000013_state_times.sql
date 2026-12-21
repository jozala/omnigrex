-- M7 slice S9: list_work_items reports since when a Started Work Item's latest Attempt is in its state, so that a
-- Dispatcher tells a second wait or stop of a slice from the first. A wait records when it began, and an activation
-- when it ended, both to the microsecond; both are NULL for the waits and activations recorded before, whose times
-- were never kept. The database enforces that only an ended activation records its end (the check below) and that a
-- wait's began_at never changes (the append-only trigger below); that an activation's ended_at never changes once
-- recorded is enforced by the repository alone, as every other change of an ended activation is.
ALTER TABLE public.coordinator_waits
    ADD COLUMN began_at timestamp with time zone;

ALTER TABLE public.coordinator_activations
    ADD COLUMN ended_at timestamp with time zone,
    ADD CONSTRAINT coordinator_activations_ended_at_check CHECK ((ended_at IS NULL) OR (state = 'ENDED'::text));

-- A wait is append-only: its declaration, its Stage output and its beginning included, never changes, it is never
-- deleted, and it changes once, when its continuation starts with the answers delivered to it or when a Human Handoff
-- closes it.
CREATE OR REPLACE FUNCTION public.reject_coordinator_wait_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.continuation_turn_request_id IS NOT NULL OR OLD.closed
        OR (NEW.work_item_id, NEW."position", NEW.activation_id, NEW.turn_request_id, NEW.agent_turn_id, NEW.outcome, NEW.outcome_summary, NEW.outcome_summary_redacted,
            NEW.outcome_output, NEW.outcome_output_redacted, NEW.outcome_operation, NEW.began_at)
            IS DISTINCT FROM (OLD.work_item_id, OLD."position", OLD.activation_id, OLD.turn_request_id, OLD.agent_turn_id, OLD.outcome, OLD.outcome_summary, OLD.outcome_summary_redacted,
            OLD.outcome_output, OLD.outcome_output_redacted, OLD.outcome_operation, OLD.began_at) THEN
        RAISE EXCEPTION 'coordinator_waits records change only once, when their continuation starts or they are closed';
    END IF;
    RETURN NEW;
END;
$$;
