-- The finished model calls of all Turns, with what each used, forever (UI-Q34, UI-Q46, decision 0112). The runtime names
-- a call within its Turn, so that one that is recorded again counts once. turn_id refers to no table, because Agent
-- Sessions and their Turns have a retention of their own.
-- cost_usd is the exact estimate of the agent runtime in US dollars, NULL for a model without a price.
CREATE TABLE public.coordinator_model_calls (
    turn_id text NOT NULL,
    call_id text NOT NULL,
    work_item_id text NOT NULL,
    stage text NOT NULL,
    model text NOT NULL,
    input_tokens bigint NOT NULL,
    output_tokens bigint NOT NULL,
    cache_read_tokens bigint NOT NULL,
    cache_write_tokens bigint NOT NULL,
    cost_usd numeric,
    CONSTRAINT coordinator_model_calls_pkey PRIMARY KEY (turn_id, call_id),
    CONSTRAINT coordinator_model_calls_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT coordinator_model_calls_names_check CHECK (((turn_id <> ''::text) AND (call_id <> ''::text) AND (stage <> ''::text) AND (model <> ''::text))),
    CONSTRAINT coordinator_model_calls_usage_check CHECK (((input_tokens >= 0) AND (output_tokens >= 0) AND (cache_read_tokens >= 0) AND (cache_write_tokens >= 0) AND (cost_usd >= (0)::numeric)))
);

CREATE INDEX coordinator_model_calls_work_item_idx ON public.coordinator_model_calls USING btree (work_item_id);
