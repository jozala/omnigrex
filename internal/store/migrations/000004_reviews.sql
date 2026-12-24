-- A Review is an entry of the conversation (UI-Q25): review holds its verdict, the commit it judged, and its inline
-- comments, which never change, and is NULL for every other kind. Its text and author are the entry's.
ALTER TABLE public.work_item_conversation
    ADD COLUMN review jsonb,
    DROP CONSTRAINT work_item_conversation_kind_check,
    ADD CONSTRAINT work_item_conversation_kind_check CHECK ((kind = ANY (ARRAY['MESSAGE'::text, 'ANSWER'::text, 'AMENDMENT'::text, 'STEERING'::text, 'HUMAN_ACTION'::text, 'QUESTIONS'::text, 'OUTCOME'::text, 'STAGE_OUTPUT'::text, 'HANDOFF'::text, 'REFUSAL'::text, 'REVIEW'::text]))),
    ADD CONSTRAINT work_item_conversation_review_check CHECK (((kind = 'REVIEW'::text) = (review IS NOT NULL)) AND ((kind <> 'REVIEW'::text) OR (comment_id = 0)));

-- An update changes only the entry of a comment, and the text of a Review that was given on the Code Host, whose link
-- it has (UI-Q6, Q46). What identifies such a Review, and whose evidence it is, stays.
CREATE OR REPLACE FUNCTION public.guard_work_item_conversation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.comment_id = 0 AND (OLD.kind <> 'REVIEW' OR OLD.url = '') OR OLD.deleted AND NEW.text <> '' OR
        OLD.kind = 'REVIEW' AND (NEW.activation_id, NEW.change_proposal, NEW.operation, NEW.url) IS DISTINCT FROM (OLD.activation_id, OLD.change_proposal, OLD.operation, OLD.url) OR
        (NEW.work_item_id, NEW."position", NEW.comment_id, NEW.author_kind, NEW.author_name, NEW.author_external_id, NEW.written_at, NEW.review) IS DISTINCT FROM
        (OLD.work_item_id, OLD."position", OLD.comment_id, OLD.author_kind, OLD.author_name, OLD.author_external_id, OLD.written_at, OLD.review) THEN
        RAISE EXCEPTION 'the entries of a conversation are kept, and only the entry of a comment or of a review on the Code Host changes with it';
    END IF;
    RETURN NEW;
END;
$$;

-- The recorded Review of the declaring activation is the evidence of a review outcome, so an activation needs no evidence
-- state of its provider any more, which held the review watermark.
ALTER TABLE public.coordinator_activations
    DROP CONSTRAINT coordinator_activations_grant_check,
    DROP COLUMN evidence_state,
    ADD CONSTRAINT coordinator_activations_grant_check CHECK (((capabilities IS NOT NULL) OR ((head IS NULL) AND (head_request IS NULL))));
