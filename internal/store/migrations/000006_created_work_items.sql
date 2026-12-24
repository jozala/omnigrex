-- A Work Item that a Workflow creates is stored at once with its link to its Source Work Item (UI-Q31), so the steps in
-- which its Issue was created first, and what recorded them, go away. A link whose Work Item was never stored, because
-- its call was cut off or its Issue was closed before that, goes too, as nothing completes it any more (UI-Q42). Its
-- Issue belongs to no Work Item then, so a binding label starts it as any other.
DROP TRIGGER coordinator_started_work_items_append_only ON public.coordinator_started_work_items;
DROP FUNCTION public.reject_coordinator_started_work_item_change();

ALTER TABLE public.coordinator_started_work_items DROP CONSTRAINT coordinator_started_work_items_linked_issue_fkey;

DELETE FROM public.coordinator_started_work_items AS link
WHERE NOT EXISTS (SELECT 1 FROM public.coordinator_work_items AS item WHERE item.id = link.work_item_id);

ALTER TABLE public.work_item_linked_issues DISABLE TRIGGER work_item_linked_issues_immutable;
DELETE FROM public.work_item_linked_issues AS linked
WHERE NOT EXISTS (SELECT 1 FROM public.coordinator_work_items AS item WHERE item.id = linked.work_item_id);
ALTER TABLE public.work_item_linked_issues ENABLE TRIGGER work_item_linked_issues_immutable;

-- The title is the Work Item's own, and the links of a source are listed by the numbers of their Work Items. Dropping a
-- column drops the checks and the indexes that name it.
ALTER TABLE public.coordinator_started_work_items
    DROP COLUMN title,
    DROP COLUMN reserved_at,
    DROP COLUMN reservation_order,
    DROP COLUMN called_at,
    DROP COLUMN settled,
    DROP COLUMN settled_at,
    DROP COLUMN linked,
    DROP COLUMN reported,
    ALTER COLUMN work_item_id SET NOT NULL,
    ADD CONSTRAINT coordinator_started_work_items_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    ADD CONSTRAINT coordinator_started_work_items_content_check CHECK (((workflow <> ''::text) AND (content_sha256 ~ '^[0-9a-f]{64}$'::text)));

CREATE TRIGGER coordinator_started_work_items_immutable BEFORE DELETE OR UPDATE ON public.coordinator_started_work_items
    FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_record_change();

-- Only the retry of an action that created an Issue asked when the action was first tried.
ALTER TABLE public.coordinator_effects DROP COLUMN first_try;

-- What the Issue of a created Work Item gets beside its texts (UI-Q31, Q51): the Linked Issue that its source had, which
-- it names and becomes a sub-issue of, and its labels. Like the Linked Issue, it is no column of a coordinator table. A
-- Work Item that a person created, or whose source had no Linked Issue, has no row.
CREATE TABLE public.work_item_issue_parents (
    work_item_id text NOT NULL,
    parent_issue_id bigint NOT NULL,
    parent_issue_number bigint NOT NULL,
    labels text[] DEFAULT '{}'::text[] NOT NULL,
    CONSTRAINT work_item_issue_parents_pkey PRIMARY KEY (work_item_id),
    CONSTRAINT work_item_issue_parents_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT work_item_issue_parents_parent_check CHECK (((parent_issue_id > 0) AND (parent_issue_number > 0)))
);

CREATE TRIGGER work_item_issue_parents_immutable BEFORE DELETE OR UPDATE ON public.work_item_issue_parents
    FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_record_change();

-- Whether the Issue is still to become a sub-issue.
ALTER TABLE public.coordinator_work_items ADD COLUMN mirror_nest_waits boolean DEFAULT false NOT NULL;
