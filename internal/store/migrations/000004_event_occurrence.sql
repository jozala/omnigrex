-- M7 slice S4 (M7-Q39): an event that a Stage's on_limit_exhausted emitted to route a human trigger's budget refusal
-- to its handling Stage records that trigger occurrence, such as its webhook delivery, NULL for any other event, so an
-- occurrence delivered again requests nothing more. It is unique in the Work Item and never changes.
ALTER TABLE public.coordinator_events
    ADD COLUMN occurrence text,
    ADD CONSTRAINT coordinator_events_occurrence_key UNIQUE (work_item_id, occurrence),
    ADD CONSTRAINT coordinator_events_occurrence_check CHECK (((occurrence IS NULL) OR (occurrence <> ''::text)));
