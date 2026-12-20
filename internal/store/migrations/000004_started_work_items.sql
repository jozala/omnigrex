-- M7 slice S1 (decision 0097): the links of the Work Items that a Dispatcher started through create_work_item to
-- their Source Work Items (M7-Q22). A link is reserved under its key, unique within its Source Work Item, before the
-- Started Work Item's subject is created, with the Workflow it is started into, its title, and the SHA-256 of its
-- content, by which a repeated call with the same key is the same Work Item (M7-Q6); reserved_at is when the key was
-- reserved, on the coordinator's clock. work_item_id and subject record the Started Work Item and its integration
-- reference once its subject exists, both NULL until then. A Work Item has at most one source (M7-Q14), and a link
-- never changes once it records its Started Work Item and is never deleted (M7-Q71).
CREATE TABLE public.coordinator_started_work_items (
    source_work_item_id text NOT NULL REFERENCES public.coordinator_work_items (id),
    key text NOT NULL,
    workflow text NOT NULL,
    title text NOT NULL,
    content_sha256 text NOT NULL,
    reserved_at timestamp with time zone NOT NULL,
    work_item_id text,
    subject jsonb,
    CONSTRAINT coordinator_started_work_items_pkey PRIMARY KEY (source_work_item_id, key),
    CONSTRAINT coordinator_started_work_items_work_item_key UNIQUE (work_item_id),
    CONSTRAINT coordinator_started_work_items_key_check CHECK (((key <> ''::text) AND (octet_length(key) <= 64))),
    CONSTRAINT coordinator_started_work_items_content_check CHECK (((workflow <> ''::text) AND (title <> ''::text)
        AND (content_sha256 ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT coordinator_started_work_items_started_check CHECK ((((work_item_id IS NULL) AND (subject IS NULL))
        OR ((work_item_id <> ''::text) AND (work_item_id <> source_work_item_id) AND (jsonb_typeof(subject) = 'object'::text))))
);

-- max_per_source counts a Source Work Item's links into one Workflow (M7-Q23).
CREATE INDEX coordinator_started_work_items_workflow_idx ON public.coordinator_started_work_items USING btree (source_work_item_id, workflow);

CREATE FUNCTION public.reject_coordinator_started_work_item_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.work_item_id IS NOT NULL
        OR (NEW.source_work_item_id, NEW.key, NEW.workflow, NEW.title, NEW.content_sha256, NEW.reserved_at)
            IS DISTINCT FROM (OLD.source_work_item_id, OLD.key, OLD.workflow, OLD.title, OLD.content_sha256, OLD.reserved_at) THEN
        RAISE EXCEPTION 'coordinator_started_work_items records change only once, when they record their Started Work Item';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER coordinator_started_work_items_append_only BEFORE DELETE OR UPDATE ON public.coordinator_started_work_items
    FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_started_work_item_change();
