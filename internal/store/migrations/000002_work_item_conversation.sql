-- When the Code Host last changed the Issue that a revision of a title and description was read from, so an edit that
-- arrives late never replaces a newer text; NULL for a revision that did not come from an Issue or lacks it.
ALTER TABLE public.work_item_revisions ADD COLUMN source_updated_at timestamp with time zone;

-- The newest revision of the title and description that a Turn request of the Work Item was prepared with, and the one
-- before it, from which the next Turn learns that the description changed (UI-Q5); NULL before the first Turn request.
ALTER TABLE public.coordinator_work_items
    ADD COLUMN shown_request_id text,
    ADD COLUMN shown_revision integer,
    ADD COLUMN shown_before integer;

-- The conversation of each Work Item (UI-Q6, Q7): one row per entry in its order. An entry whose text a record of the
-- Work Item or of its collaboration holds references that record and has no text. operation identifies what recorded the
-- entry, once per kind; comment_id is the comment that the entry was ingested from. Entries are never deleted, and an
-- update changes only the entry of a comment (UI-Q46).
CREATE TABLE public.work_item_conversation (
    work_item_id text NOT NULL,
    "position" bigint NOT NULL,
    kind text NOT NULL,
    author_kind text NOT NULL,
    author_name text NOT NULL,
    author_external_id text NOT NULL,
    written_at timestamp with time zone NOT NULL,
    text text NOT NULL,
    operation text NOT NULL,
    activation_id text NOT NULL,
    attempt_number integer NOT NULL,
    round_id text NOT NULL,
    input_id text NOT NULL,
    comment_id bigint NOT NULL,
    url text NOT NULL,
    change_proposal bigint NOT NULL,
    source_updated_at timestamp with time zone,
    backfilled boolean NOT NULL,
    edited boolean NOT NULL,
    deleted boolean NOT NULL,
    CONSTRAINT work_item_conversation_pkey PRIMARY KEY (work_item_id, "position"),
    CONSTRAINT work_item_conversation_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT work_item_conversation_position_check CHECK (("position" > 0)),
    CONSTRAINT work_item_conversation_kind_check CHECK ((kind = ANY (ARRAY['MESSAGE'::text, 'ANSWER'::text, 'AMENDMENT'::text, 'STEERING'::text, 'HUMAN_ACTION'::text, 'QUESTIONS'::text, 'OUTCOME'::text, 'STAGE_OUTPUT'::text, 'HANDOFF'::text, 'REFUSAL'::text]))),
    CONSTRAINT work_item_conversation_author_check CHECK (((author_kind = ANY (ARRAY['OMNIGREX_USER'::text, 'GITHUB_USER'::text, 'OMNIGREX'::text, 'AGENT'::text, 'BOT'::text])) AND (author_name <> ''::text))),
    CONSTRAINT work_item_conversation_source_check CHECK (((comment_id > 0) OR ((comment_id = 0) AND (operation <> ''::text)))),
    CONSTRAINT work_item_conversation_deleted_check CHECK (((NOT deleted) OR (text = ''::text)))
);

CREATE UNIQUE INDEX work_item_conversation_comment_key ON public.work_item_conversation USING btree (work_item_id, comment_id) WHERE (comment_id <> 0);

CREATE UNIQUE INDEX work_item_conversation_operation_key ON public.work_item_conversation USING btree (work_item_id, kind, operation) WHERE (operation <> ''::text);

CREATE FUNCTION public.guard_work_item_conversation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.comment_id = 0 OR OLD.deleted AND NEW.text <> '' OR
        (NEW.work_item_id, NEW."position", NEW.comment_id, NEW.author_kind, NEW.author_name, NEW.author_external_id, NEW.written_at) IS DISTINCT FROM
        (OLD.work_item_id, OLD."position", OLD.comment_id, OLD.author_kind, OLD.author_name, OLD.author_external_id, OLD.written_at) THEN
        RAISE EXCEPTION 'the entries of a conversation are kept, and only the entry of a comment changes with it';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER work_item_conversation_guard BEFORE DELETE OR UPDATE ON public.work_item_conversation FOR EACH ROW EXECUTE FUNCTION public.guard_work_item_conversation();
