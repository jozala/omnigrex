-- Runtime measurements only: unknown historical and older-image timing stays NULL.
ALTER TABLE public.coordinator_model_calls
    ADD COLUMN started_at timestamptz,
    ADD COLUMN duration_ms bigint,
    ADD CONSTRAINT coordinator_model_calls_started_at_check CHECK (started_at >= '1970-01-01Z'::timestamptz AND started_at <= '9999-12-31T23:59:59.999Z'::timestamptz),
    ADD CONSTRAINT coordinator_model_calls_duration_check CHECK (duration_ms >= 0 AND duration_ms <= 9007199254740991);
