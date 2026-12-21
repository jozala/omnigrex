-- M7 slice S2 (decision 0097): depends_on holds the keys of the Started Work Items of the same Source Work Item that a
-- Started Work Item depends on, recorded with its link when its key is reserved and never changed, since it counts as
-- content (M7-Q40); the coordinator does not act on it in M7. reservation_order numbers the links in the order their
-- keys were reserved, which a source's reservations serialize, so list_work_items lists a source's links newest first
-- (M7-Q28) without relying on the coordinator's clock.
ALTER TABLE public.coordinator_started_work_items
    ADD COLUMN depends_on text[] NOT NULL DEFAULT '{}'::text[],
    ADD COLUMN reservation_order bigint GENERATED ALWAYS AS IDENTITY,
    ADD CONSTRAINT coordinator_started_work_items_depends_on_check CHECK (((cardinality(depends_on) <= 100)
        AND (array_position(depends_on, NULL::text) IS NULL) AND (array_position(depends_on, ''::text) IS NULL)
        AND (array_position(depends_on, key) IS NULL)));

CREATE UNIQUE INDEX coordinator_started_work_items_order_idx ON public.coordinator_started_work_items USING btree (source_work_item_id, reservation_order);

CREATE OR REPLACE FUNCTION public.reject_coordinator_started_work_item_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE'
        OR (NEW.source_work_item_id, NEW.key, NEW.workflow, NEW.title, NEW.content_sha256, NEW.reserved_at, NEW.depends_on, NEW.reservation_order)
            IS DISTINCT FROM (OLD.source_work_item_id, OLD.key, OLD.workflow, OLD.title, OLD.content_sha256, OLD.reserved_at, OLD.depends_on, OLD.reservation_order)
        OR (OLD.work_item_id IS NOT NULL AND (NEW.work_item_id, NEW.subject) IS DISTINCT FROM (OLD.work_item_id, OLD.subject))
        OR NEW.called_at < OLD.called_at
        OR (OLD.work_item_id IS NOT NULL AND NEW.called_at <> OLD.called_at)
        OR (OLD.linked IS NOT NULL AND NEW.linked IS DISTINCT FROM OLD.linked)
        OR (OLD.settled IS NOT NULL AND (NEW.settled, NEW.settled_at) IS DISTINCT FROM (OLD.settled, OLD.settled_at)
            AND NOT (OLD.settled = 'RETIRED' AND NEW.settled IS NULL AND OLD.work_item_id IS NULL)) THEN
        RAISE EXCEPTION 'coordinator_started_work_items records change only when they are called again, record their Started Work Item or its linking comment, or settle once';
    END IF;
    RETURN NEW;
END;
$$;
