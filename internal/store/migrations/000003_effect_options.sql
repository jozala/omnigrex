-- M6 slice P5 (decision 0096): the options of a Definition action that are its kind's own members, such as the title
-- prefix and the labels of a github_issue_create action, as the action's canonical JSON object, which the effect passes
-- to its provider; NULL for an action without any, and never changed once queued. first_try is when the effect's
-- first try was claimed, NULL before it, and never changes once recorded, so a provider can bound what an earlier
-- try may have done.
ALTER TABLE public.coordinator_effects
    ADD COLUMN options text,
    ADD COLUMN first_try timestamp with time zone;
