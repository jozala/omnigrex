-- M7 slice S5 (decision 0099): the Human Handoff causes of a github_merge Stage. MERGE_REFUSED is a merge that
-- cannot happen: the Work Item has no review_approved declaration that a later review_changes_requested did not
-- supersede, GitHub refused the merge or denied the Developer App permission, or the comparison of the base branch
-- with the approved head, or the branch policy of a base that head is behind, can never be read (M7-Q25, Q26).
-- MERGE_TIMED_OUT is a merge whose deadline passed first (M7-Q26).
ALTER TABLE public.coordinator_attempts DROP CONSTRAINT coordinator_attempts_handoff_cause_check;

ALTER TABLE public.coordinator_attempts ADD CONSTRAINT coordinator_attempts_handoff_cause_check CHECK (
    (handoff_cause IS NULL) OR (handoff_cause = ANY (ARRAY['LIMIT_EXHAUSTED'::text, 'EFFECT_FAILED'::text, 'NO_OUTCOME'::text,
        'STEP_BUDGET_EXHAUSTED'::text, 'PROMPT_FAILED'::text, 'TURN_FAILED'::text, 'MUTATIONS_UNRECONCILED'::text, 'BLOCKED'::text,
        'CHECKS_TIMED_OUT'::text, 'CHANGE_PROPOSAL_CHANGED'::text, 'CHECKS_UNREADABLE'::text, 'MERGE_REFUSED'::text,
        'MERGE_TIMED_OUT'::text])));
