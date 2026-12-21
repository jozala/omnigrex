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
