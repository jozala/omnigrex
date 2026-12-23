-- What the Linked Issue of a Work Item holds of its title, description, and state, as far as Omnigrex knows (UI-Q5):
-- the number of the revision whose title and of the one whose description it holds, 0 for none, each with the Code
-- Host's time at which it is known to hold it, and whether a closing or reopening in Omnigrex waits to be seen on it.
-- mirror_changes counts the changes that the mirroring has to handle, and mirror_asked_at is when somebody asked for a
-- new Issue.
ALTER TABLE public.coordinator_work_items
    ADD COLUMN mirror_changes bigint DEFAULT 0 NOT NULL,
    ADD COLUMN mirrored_title integer DEFAULT 0 NOT NULL,
    ADD COLUMN mirrored_title_at timestamp with time zone,
    ADD COLUMN mirrored_description integer DEFAULT 0 NOT NULL,
    ADD COLUMN mirrored_description_at timestamp with time zone,
    ADD COLUMN mirror_state_waits boolean DEFAULT false NOT NULL,
    ADD COLUMN mirror_asked_at timestamp with time zone;

-- The submission that wrote a revision in Omnigrex, so that a repeated one writes none (UI-Q12), or '' for another one.
ALTER TABLE public.work_item_revisions ADD COLUMN operation text DEFAULT ''::text NOT NULL;

-- The two lanes in which a Work Item is mirrored to its Linked Issue (UI-Q41): its conversation up to the entry at
-- position handled, and its title, description, and state up to the change number handled. failure is why the last thing
-- that was not mirrored was given up, until mirroring works again. The lanes start when a Work Item is first linked.
CREATE TABLE public.coordinator_mirroring (
    work_item_id text NOT NULL,
    lane text NOT NULL,
    handled bigint NOT NULL,
    tries integer DEFAULT 0 NOT NULL,
    not_before timestamp with time zone,
    claimed_until timestamp with time zone,
    failure text DEFAULT ''::text NOT NULL,
    failed_at timestamp with time zone,
    CONSTRAINT coordinator_mirroring_pkey PRIMARY KEY (work_item_id, lane),
    CONSTRAINT coordinator_mirroring_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT coordinator_mirroring_lane_check CHECK ((lane = ANY (ARRAY['CONVERSATION'::text, 'ISSUE'::text]))),
    CONSTRAINT coordinator_mirroring_counts_check CHECK (((handled >= 0) AND (tries >= 0)))
);

-- A Work Item that is linked already is in step with its Issue: mirroring starts with what comes next (UI-Q42).
UPDATE public.coordinator_work_items AS item SET
    mirrored_title = held.revision, mirrored_title_at = held.at,
    mirrored_description = held.revision, mirrored_description_at = held.at
FROM (SELECT work_item_id, count(*) AS revision, max(source_updated_at) AS at FROM public.work_item_revisions GROUP BY work_item_id) AS held
WHERE held.work_item_id = item.id AND EXISTS (SELECT 1 FROM public.work_item_linked_issues AS linked WHERE linked.work_item_id = item.id);

INSERT INTO public.coordinator_mirroring (work_item_id, lane, handled)
SELECT item.id, 'CONVERSATION', COALESCE((SELECT max(entry."position") FROM public.work_item_conversation AS entry WHERE entry.work_item_id = item.id), 0)
FROM public.coordinator_work_items AS item JOIN public.work_item_linked_issues AS linked ON linked.work_item_id = item.id
UNION ALL
SELECT item.id, 'ISSUE', 0
FROM public.coordinator_work_items AS item JOIN public.work_item_linked_issues AS linked ON linked.work_item_id = item.id;

-- An action on the Change Proposal that was queued while the Work Item had none names it only once the action comes next,
-- so that closing a Work Item in Omnigrex never waits for GitHub (UI-Q41).
ALTER TABLE public.coordinator_effects
    DROP CONSTRAINT coordinator_effects_change_proposal_check,
    ADD CONSTRAINT coordinator_effects_change_proposal_check CHECK ((((change_proposal IS NULL) OR (on_change_proposal AND (jsonb_typeof(change_proposal) = 'object'::text))) AND ((NOT on_change_proposal) OR (change_proposal IS NOT NULL) OR (state <> 'DONE'::text))));
