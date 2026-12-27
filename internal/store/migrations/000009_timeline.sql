-- When the Attempt was completed or cancelled, which the timeline of the Work Item tells (UI-Q7), NULL for any other
-- Attempt and for one that ended before this migration. handoff_at tells the end of one in Human Handoff.
ALTER TABLE public.coordinator_attempts ADD COLUMN ended_at timestamp with time zone;

-- When the activation became active, NULL for one that never was and for one that started before this migration.
ALTER TABLE public.coordinator_activations ADD COLUMN started_at timestamp with time zone;
