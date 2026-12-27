-- Whether a Change Proposal of the Work Item was merged or closed on the Code Host, and the reference of that Change
-- Proposal, which another one may have replaced since (UI-Q22). NULL while no end is known, and for one that ended
-- before this migration.
ALTER TABLE public.coordinator_work_items
    ADD COLUMN change_proposal_end text,
    ADD COLUMN ended_change_proposal jsonb,
    ADD CONSTRAINT coordinator_work_items_change_proposal_end_check CHECK ((((change_proposal_end IS NULL) AND (ended_change_proposal IS NULL)) OR ((change_proposal_end = ANY (ARRAY['merged'::text, 'closed'::text])) AND (ended_change_proposal IS NOT NULL) AND (jsonb_typeof(ended_change_proposal) = 'object'::text))));
