-- The Reviews that people give in Omnigrex are posted on the pull request that they judged, which a Work Item without a
-- Linked Issue has too (UI-Q26). So they have a lane of their own, which every Work Item has from its creation. It holds
-- the position of the last such Review handled; no released version has recorded one yet.
ALTER TABLE public.coordinator_mirroring
    DROP CONSTRAINT coordinator_mirroring_lane_check,
    ADD CONSTRAINT coordinator_mirroring_lane_check CHECK ((lane = ANY (ARRAY['CONVERSATION'::text, 'ISSUE'::text, 'REVIEWS'::text])));

INSERT INTO public.coordinator_mirroring (work_item_id, lane, handled)
SELECT item.id, 'REVIEWS', COALESCE((SELECT max(entry."position") FROM public.work_item_conversation AS entry WHERE entry.work_item_id = item.id), 0)
FROM public.coordinator_work_items AS item;

-- The worker looks for them in every Work Item each time, so it must not read whole conversations.
CREATE INDEX work_item_conversation_posted_reviews_idx ON public.work_item_conversation USING btree (work_item_id, "position")
    WHERE ((kind = 'REVIEW'::text) AND (author_kind = 'OMNIGREX_USER'::text) AND (change_proposal <> 0));
