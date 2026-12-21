-- M7 slice S7 (decision 0101): Side Pull Requests. A repository_publish activation, which runs no Turn, records with its
-- decided outcome the number of the Work Item's own plan revision it published, published_revision, counted from 1,
-- when its Stage publishes the Work Item's own plan (document: plan); it is NULL for every other activation. A Work
-- Item's current plan is its latest revision that such an activation published, or its latest revision when none was
-- published (M7-Q68). The number names one of the Work Item's plan revisions, which the coordinator checks, since the
-- revision is recorded on another activation.
ALTER TABLE public.coordinator_activations
    ADD COLUMN published_revision integer,
    ADD CONSTRAINT coordinator_activations_published_revision_check CHECK (
        (published_revision IS NULL)
        OR ((published_revision >= 1) AND (outcome IS NOT NULL) AND (checks_started IS NOT NULL) AND (plan_revision IS NULL)));

-- The Human Handoff causes of a repository_publish Stage (M7-Q43, Q54). PUBLISH_REFUSED is a plan that cannot be
-- published: the Work Item holds no plan to publish, a placeholder of the Stage's path or message has no value, the
-- Stage's path or message is invalid, GitHub refused the branch, the commit, the Pull Request, the comment that links
-- it on the Issue, or the merge, the required checks failed, the Side Pull Request conflicts, or it was closed or
-- changed by someone else before the Stage published the plan through it. PUBLISH_TIMED_OUT is a publication whose
-- deadline passed first.
ALTER TABLE public.coordinator_attempts DROP CONSTRAINT coordinator_attempts_handoff_cause_check;

ALTER TABLE public.coordinator_attempts ADD CONSTRAINT coordinator_attempts_handoff_cause_check CHECK (
    (handoff_cause IS NULL) OR (handoff_cause = ANY (ARRAY['LIMIT_EXHAUSTED'::text, 'EFFECT_FAILED'::text, 'NO_OUTCOME'::text,
        'STEP_BUDGET_EXHAUSTED'::text, 'PROMPT_FAILED'::text, 'TURN_FAILED'::text, 'MUTATIONS_UNRECONCILED'::text, 'BLOCKED'::text,
        'CHECKS_TIMED_OUT'::text, 'CHANGE_PROPOSAL_CHANGED'::text, 'CHECKS_UNREADABLE'::text, 'MERGE_REFUSED'::text,
        'MERGE_TIMED_OUT'::text, 'PUBLISH_REFUSED'::text, 'PUBLISH_TIMED_OUT'::text])));
