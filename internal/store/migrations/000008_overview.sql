-- The people who use Omnigrex through its UI, by their identity at the authentication proxy, with the display name and
-- the email address, '' for none, that it gave last (UI-Q19).
CREATE TABLE public.omnigrex_users (
    id text NOT NULL,
    name text NOT NULL,
    email text NOT NULL,
    first_seen_at timestamp with time zone NOT NULL,
    CONSTRAINT omnigrex_users_pkey PRIMARY KEY (id),
    CONSTRAINT omnigrex_users_identity_check CHECK (((id <> ''::text) AND (name <> ''::text)))
);

-- When the Attempt started, from which the overview counts the elapsed time (UI-Q23), NULL for one that started before
-- this migration.
ALTER TABLE public.coordinator_attempts ADD COLUMN started_at timestamp with time zone;

-- What the checks of a Change Proposal of the Work Item last came to, and the reference of that Change Proposal, which
-- another one may have replaced since (UI-Q23). NULL until such checks end.
ALTER TABLE public.coordinator_work_items
    ADD COLUMN checks_outcome text,
    ADD COLUMN checks_change_proposal jsonb,
    ADD CONSTRAINT coordinator_work_items_last_checks_check CHECK ((((checks_outcome IS NULL) AND (checks_change_proposal IS NULL)) OR ((checks_outcome = ANY (ARRAY['passed'::text, 'failed'::text, 'timed_out'::text])) AND (checks_change_proposal IS NOT NULL) AND (jsonb_typeof(checks_change_proposal) = 'object'::text))));
