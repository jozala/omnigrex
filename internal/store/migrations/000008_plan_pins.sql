-- M7 slice S6 (decision 0100): the Pinned plans of a Started Work Item (M7-Q34, Q42). plan_pins lists, nearest source
-- first, the plan revisions that the Started Work Item references from its creation: its Source Work Item's current plan,
-- if any, and every plan the source pinned, to the root, at the revisions the source pinned. Each entry names a Work
-- Item, work_item, and the number of one of its plan revisions, revision, counted from 1 (M6-Q6); the plan's text,
-- commit, and Issue stay in the pinned Work Item's records, so nothing is copied. The pins are those of the latest call
-- that may create the Started Work Item's subject: recorded with the reservation, replaced by each call again before it
-- creates anything while work_item_id is NULL, and never changed once the row records its Started Work Item, so a later
-- plan revision of a source never changes the pins of a Work Item that exists; a link reserved before this migration
-- pins nothing. They are kept as long as the link, which is never deleted (M7-Q35).
ALTER TABLE public.coordinator_started_work_items
    ADD COLUMN plan_pins jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD CONSTRAINT coordinator_started_work_items_plan_pins_check CHECK ((jsonb_typeof(plan_pins) = 'array'::text));

CREATE OR REPLACE FUNCTION public.reject_coordinator_started_work_item_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE'
        OR (NEW.source_work_item_id, NEW.key, NEW.workflow, NEW.title, NEW.content_sha256, NEW.reserved_at)
            IS DISTINCT FROM (OLD.source_work_item_id, OLD.key, OLD.workflow, OLD.title, OLD.content_sha256, OLD.reserved_at)
        OR (OLD.work_item_id IS NOT NULL AND (NEW.work_item_id, NEW.subject, NEW.plan_pins) IS DISTINCT FROM (OLD.work_item_id, OLD.subject, OLD.plan_pins))
        OR NEW.called_at < OLD.called_at
        OR (OLD.work_item_id IS NOT NULL AND NEW.called_at <> OLD.called_at)
        OR (OLD.linked IS NOT NULL AND NEW.linked IS DISTINCT FROM OLD.linked)
        OR (OLD.settled IS NOT NULL AND (NEW.settled, NEW.settled_at) IS DISTINCT FROM (OLD.settled, OLD.settled_at)
            AND NOT (OLD.settled = 'RETIRED' AND NEW.settled IS NULL AND OLD.work_item_id IS NULL)) THEN
        RAISE EXCEPTION 'coordinator_started_work_items records change only when they are called again, record their Started Work Item or its linking comment, or settle once; their plan pins change only before they record their Started Work Item';
    END IF;
    RETURN NEW;
END;
$$;
