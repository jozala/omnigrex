-- M6 slice P5 (decision 0093): the options of a Definition action that are its kind's own members, such as the title
-- prefix and the labels of a github_issue_create action, as the action's canonical JSON object, which the effect passes
-- to its provider; NULL for an action without any, and never changed once queued.
ALTER TABLE public.coordinator_effects
    ADD COLUMN options text;
