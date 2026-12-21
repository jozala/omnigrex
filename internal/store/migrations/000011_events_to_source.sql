-- M7 slice S3 (decision 0098): events between a Started Work Item and its Source Work Item. to_source marks an event
-- that the Work Item sends to its Source Work Item, an omnigrex_event action with to: source or the built-in
-- work_item.closed (M7-Q24, Q78), which activates nothing in its own Work Item and which an effect of its own delivers.
-- sender_work_item_id records the Started Work Item that sent an event to this Work Item, its Source Work Item, NULL for
-- an event of the Work Item itself: such an event names no source activation of this Work Item, its source_stage is the
-- sender's Stage or empty when the sender has none, and it is refused ATTEMPT_INACTIVE when the source's latest Attempt
-- was not active, so it started nothing (M7-Q24, Q36). Both never change, as no event does.
ALTER TABLE public.coordinator_events
    ALTER COLUMN source_activation_id DROP NOT NULL,
    ADD COLUMN to_source boolean DEFAULT false NOT NULL,
    ADD COLUMN sender_work_item_id text,
    DROP CONSTRAINT coordinator_events_identity_check,
    ADD CONSTRAINT coordinator_events_identity_check CHECK (((id <> ''::text) AND (name <> ''::text) AND (CASE WHEN (sender_work_item_id IS NULL)
        THEN ((source_activation_id IS NOT NULL) AND (source_stage <> ''::text))
        ELSE ((sender_work_item_id <> ''::text) AND (sender_work_item_id <> work_item_id) AND (source_activation_id IS NULL)
            AND (NOT to_source) AND (revision IS NULL) AND (occurrence IS NULL)) END))),
    DROP CONSTRAINT coordinator_events_refusal_check,
    ADD CONSTRAINT coordinator_events_refusal_check CHECK (((refusal IS NULL) OR ((activation_id IS NULL) AND (CASE refusal
        WHEN 'BUDGET_EXHAUSTED'::text THEN true
        WHEN 'ATTEMPT_COMPLETED'::text THEN (sender_work_item_id IS NULL)
        WHEN 'ATTEMPT_INACTIVE'::text THEN (sender_work_item_id IS NOT NULL)
        ELSE false END)))),
    ADD CONSTRAINT coordinator_events_to_source_check CHECK (((NOT to_source) OR ((activation_id IS NULL) AND (refusal IS NULL) AND (occurrence IS NULL))));

-- reported records, on a CLOSED link only, that the built-in work_item.closed of its closure reached the Source Work
-- Item (M7-Q78). The CLOSED settlement records the closure first, so the effect worker delivers the event and then
-- reports it without reading the Issue again; a report is final. The links settled CLOSED before this migration
-- predate the event and count as reported.
ALTER TABLE public.coordinator_started_work_items
    ADD COLUMN reported boolean DEFAULT false NOT NULL;

UPDATE public.coordinator_started_work_items SET reported = true WHERE settled = 'CLOSED';

ALTER TABLE public.coordinator_started_work_items
    ADD CONSTRAINT coordinator_started_work_items_reported_check CHECK (((NOT reported) OR (settled = 'CLOSED'::text)));

DROP INDEX public.coordinator_started_work_items_unfinished_idx;

CREATE INDEX coordinator_started_work_items_unfinished_idx ON public.coordinator_started_work_items USING btree (reserved_at, source_work_item_id, key)
    WHERE ((settled IS NULL) OR ((settled = 'CLOSED'::text) AND (NOT reported)) OR ((work_item_id IS NOT NULL) AND (linked IS NULL)));

CREATE OR REPLACE FUNCTION public.reject_coordinator_started_work_item_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE'
        OR (NEW.source_work_item_id, NEW.key, NEW.workflow, NEW.title, NEW.content_sha256, NEW.reserved_at, NEW.depends_on, NEW.reservation_order)
            IS DISTINCT FROM (OLD.source_work_item_id, OLD.key, OLD.workflow, OLD.title, OLD.content_sha256, OLD.reserved_at, OLD.depends_on, OLD.reservation_order)
        OR (OLD.work_item_id IS NOT NULL AND (NEW.work_item_id, NEW.subject, NEW.plan_pins) IS DISTINCT FROM (OLD.work_item_id, OLD.subject, OLD.plan_pins))
        OR NEW.called_at < OLD.called_at
        OR (OLD.work_item_id IS NOT NULL AND NEW.called_at <> OLD.called_at)
        OR (OLD.linked IS NOT NULL AND NEW.linked IS DISTINCT FROM OLD.linked)
        OR (OLD.reported AND NOT NEW.reported)
        OR (OLD.settled IS NOT NULL AND (NEW.settled, NEW.settled_at) IS DISTINCT FROM (OLD.settled, OLD.settled_at)
            AND NOT (OLD.settled = 'RETIRED' AND NEW.settled IS NULL AND OLD.work_item_id IS NULL)) THEN
        RAISE EXCEPTION 'coordinator_started_work_items records change only when they are called again, record their Started Work Item, its linking comment, or its report, or settle once; their plan pins change only before they record their Started Work Item';
    END IF;
    RETURN NEW;
END;
$$;
