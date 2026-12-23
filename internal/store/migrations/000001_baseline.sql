-- Clean baseline of native Work Items (M8, decision 0106): platform tables keyed by an opaque owner (owner kind and
-- owner id), and the provider-neutral tables of the configurable coordinator at the end. It replaces every earlier
-- migration, so an installation starts from an empty database (decision 0084). Later changes add forward migrations.

CREATE FUNCTION public.initialize_participant_state_binding() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO retained_runtime_states (agent_participant_id, format, metadata)
    VALUES (NEW.id, 'pi-session/v3', jsonb_build_object('version', 1, 'subpath', NEW.runtime_state_path));
    RETURN NEW;
END;
$$;

CREATE FUNCTION public.enforce_one_human_controlled_session_per_owner() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    session_owner_kind text;
    session_owner_id text;
BEGIN
    IF NEW.control_owner <> 'HUMAN' OR NEW.status NOT IN ('ACTIVE', 'RETAINED') THEN
        RETURN NEW;
    END IF;
    SELECT owner_kind, owner_id INTO session_owner_kind, session_owner_id
    FROM public.agent_participants WHERE id = NEW.agent_participant_id;
    -- The owner lock of the store serializes every writer of the owner's
    -- Sessions, so the check below sees each committed human control.
    PERFORM pg_advisory_xact_lock(hashtextextended('platform-owner:' || session_owner_id, 0));
    IF EXISTS (
        SELECT 1 FROM public.agent_sessions AS session
        JOIN public.agent_participants AS participant ON participant.id = session.agent_participant_id
        WHERE participant.owner_kind = session_owner_kind AND participant.owner_id = session_owner_id
          AND session.id <> NEW.id AND session.control_owner = 'HUMAN' AND session.status IN ('ACTIVE', 'RETAINED')
    ) THEN
        RAISE EXCEPTION 'only one Agent Session of an owner may be human-controlled'
            USING ERRCODE = 'unique_violation';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION public.protect_agent_participant_binding() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_kind IS DISTINCT FROM OLD.owner_kind
       OR NEW.owner_id IS DISTINCT FROM OLD.owner_id
       OR NEW.runtime_profile_name IS DISTINCT FROM OLD.runtime_profile_name
       OR NEW.runtime_profile_version IS DISTINCT FROM OLD.runtime_profile_version
       OR NEW.runtime_profile_content_sha256 IS DISTINCT FROM OLD.runtime_profile_content_sha256
       OR NEW.runtime_image_digest IS DISTINCT FROM OLD.runtime_image_digest
       OR NEW.runtime_state_path IS DISTINCT FROM OLD.runtime_state_path THEN
        RAISE EXCEPTION 'Agent Participant owner and Runtime binding are immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION public.protect_execution_backend_binding() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'Execution Backend binding is immutable';
    END IF;
    IF NEW.family IS DISTINCT FROM OLD.family
       OR NEW.contract_version IS DISTINCT FROM OLD.contract_version
       OR NEW.namespace IS DISTINCT FROM OLD.namespace THEN
        RAISE EXCEPTION 'Execution Backend binding is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION public.protect_preparation_only_cleanup_proof() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.preparation_only_cleanup THEN
        IF TG_OP = 'DELETE' THEN
            RAISE EXCEPTION 'Preparation-only cleanup proof is immutable';
        END IF;
        IF NOT NEW.preparation_only_cleanup
           OR NEW.agent_turn_id IS DISTINCT FROM OLD.agent_turn_id
           OR NEW.execution_epoch IS DISTINCT FROM OLD.execution_epoch
           OR NEW.identity IS DISTINCT FROM OLD.identity THEN
            RAISE EXCEPTION 'Preparation-only cleanup proof is immutable';
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION public.protect_retained_state_binding() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.agent_participant_id IS DISTINCT FROM OLD.agent_participant_id
       OR NEW.format IS DISTINCT FROM OLD.format
       OR NEW.metadata IS DISTINCT FROM OLD.metadata
       OR (OLD.initialized AND NOT NEW.initialized) THEN
        RAISE EXCEPTION 'Retained Runtime State binding is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION public.protect_runtime_session_identity() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF (OLD.runtime_session_id IS NOT NULL AND NEW.runtime_session_id IS DISTINCT FROM OLD.runtime_session_id)
       OR (OLD.runtime_capabilities IS NOT NULL AND NEW.runtime_capabilities IS DISTINCT FROM OLD.runtime_capabilities) THEN
        RAISE EXCEPTION 'Runtime Agent Session identity and capabilities are immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION public.reject_runtime_profile_compatibility_result_mutation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    RAISE EXCEPTION 'Runtime Profile compatibility results are immutable';
END;
$$;

CREATE FUNCTION public.reject_runtime_profile_contract_mutation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    RAISE EXCEPTION 'Runtime Profile contracts are immutable';
END;
$$;

CREATE FUNCTION public.reject_workspace_capture_mutation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    RAISE EXCEPTION 'Workspace Capture identity and digest are immutable';
END;
$$;

CREATE TABLE public.agent_participants (
    id uuid NOT NULL,
    runtime_profile_name text NOT NULL,
    runtime_profile_version text NOT NULL,
    runtime_image_digest text NOT NULL,
    github_app_actor_id bigint,
    runtime_state_path text NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    state_deleted_at timestamp with time zone,
    runtime_profile_content_sha256 text NOT NULL,
    owner_kind text NOT NULL,
    owner_id text NOT NULL,
    CONSTRAINT agent_participants_github_app_actor_id_check CHECK ((github_app_actor_id > 0)),
    CONSTRAINT agent_participants_owner_id_check CHECK (((owner_id <> ''::text) AND (octet_length(owner_id) <= 256))),
    CONSTRAINT agent_participants_owner_kind_check CHECK ((owner_kind ~ '^[a-z][a-z0-9_-]{0,63}$'::text)),
    CONSTRAINT agent_participants_runtime_image_digest_check CHECK ((runtime_image_digest <> ''::text)),
    CONSTRAINT agent_participants_runtime_profile_content_sha256_check CHECK ((runtime_profile_content_sha256 ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT agent_participants_runtime_profile_name_check CHECK ((runtime_profile_name = 'pi-rpc'::text)),
    CONSTRAINT agent_participants_runtime_profile_version_check CHECK ((runtime_profile_version = 'v2'::text)),
    CONSTRAINT agent_participants_runtime_state_path_check CHECK ((runtime_state_path <> ''::text))
);

CREATE TABLE public.agent_sessions (
    id uuid NOT NULL,
    agent_participant_id uuid NOT NULL,
    session_number integer NOT NULL,
    runtime_profile_name text NOT NULL,
    runtime_profile_version text NOT NULL,
    runtime_image_digest text NOT NULL,
    runtime_state_path text NOT NULL,
    status text NOT NULL,
    control_owner text DEFAULT 'AUTOMATION'::text NOT NULL,
    control_revision bigint DEFAULT 1 NOT NULL,
    controller_id text,
    control_acquired_at timestamp with time zone,
    next_execution_epoch bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    activated_at timestamp with time zone,
    retained_at timestamp with time zone,
    state_deleted_at timestamp with time zone,
    next_turn_number bigint DEFAULT 1 NOT NULL,
    runtime_profile_content_sha256 text NOT NULL,
    human_prompt_token uuid,
    human_prompt_leased_at timestamp with time zone,
    human_prompt_lease_expires_at timestamp with time zone,
    human_prompt_heartbeat_at timestamp with time zone,
    runtime_session_id text,
    runtime_capabilities jsonb,
    CONSTRAINT agent_sessions_active_identifier_check CHECK (((status <> 'ACTIVE'::text) OR ((runtime_session_id IS NOT NULL) AND (runtime_capabilities IS NOT NULL)))),
    CONSTRAINT agent_sessions_control_metadata_check CHECK ((((controller_id IS NULL) AND (control_acquired_at IS NULL)) OR ((controller_id IS NOT NULL) AND (controller_id <> ''::text) AND (control_acquired_at IS NOT NULL)))),
    CONSTRAINT agent_sessions_control_owner_check CHECK ((control_owner = ANY (ARRAY['AUTOMATION'::text, 'HUMAN'::text]))),
    CONSTRAINT agent_sessions_control_revision_check CHECK ((control_revision > 0)),
    CONSTRAINT agent_sessions_deleted_check CHECK (((status = 'DELETED'::text) = (state_deleted_at IS NOT NULL))),
    CONSTRAINT agent_sessions_human_prompt_lease_check CHECK ((((human_prompt_token IS NULL) AND (human_prompt_leased_at IS NULL) AND (human_prompt_lease_expires_at IS NULL) AND (human_prompt_heartbeat_at IS NULL)) OR ((human_prompt_token IS NOT NULL) AND (human_prompt_leased_at IS NOT NULL) AND (human_prompt_lease_expires_at IS NOT NULL) AND (human_prompt_heartbeat_at IS NOT NULL) AND (control_owner = 'HUMAN'::text) AND (status = ANY (ARRAY['ACTIVE'::text, 'RETAINED'::text])) AND (human_prompt_lease_expires_at > human_prompt_leased_at) AND (human_prompt_heartbeat_at >= human_prompt_leased_at) AND (human_prompt_lease_expires_at > human_prompt_heartbeat_at)))),
    CONSTRAINT agent_sessions_next_execution_epoch_check CHECK ((next_execution_epoch > 0)),
    CONSTRAINT agent_sessions_next_turn_number_check CHECK ((next_turn_number > 0)),
    CONSTRAINT agent_sessions_runtime_capabilities_check CHECK (((runtime_capabilities IS NULL) OR ((runtime_session_id IS NOT NULL) AND (jsonb_typeof(runtime_capabilities) = 'object'::text)))),
    CONSTRAINT agent_sessions_runtime_identity_check CHECK (((runtime_session_id IS NULL) OR ((runtime_profile_name = 'pi-rpc'::text) AND (runtime_profile_version = 'v2'::text) AND (runtime_session_id = (id)::text)))),
    CONSTRAINT agent_sessions_runtime_image_digest_check CHECK ((runtime_image_digest <> ''::text)),
    CONSTRAINT agent_sessions_runtime_profile_content_sha256_check CHECK ((runtime_profile_content_sha256 ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT agent_sessions_runtime_profile_name_check CHECK ((runtime_profile_name = 'pi-rpc'::text)),
    CONSTRAINT agent_sessions_runtime_profile_version_check CHECK ((runtime_profile_version = 'v2'::text)),
    CONSTRAINT agent_sessions_runtime_state_path_check CHECK ((runtime_state_path <> ''::text)),
    CONSTRAINT agent_sessions_session_number_check CHECK ((session_number > 0)),
    CONSTRAINT agent_sessions_status_check CHECK ((status = ANY (ARRAY['CREATING'::text, 'ACTIVE'::text, 'RETAINED'::text, 'DELETED'::text, 'FAILED'::text])))
);


CREATE TABLE public.agent_turn_requests (
    id text NOT NULL,
    agent_turn_id uuid NOT NULL,
    agent_session_id uuid NOT NULL,
    route text NOT NULL,
    intent jsonb NOT NULL,
    capabilities jsonb NOT NULL,
    digest text NOT NULL,
    accepted_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    cancellation_requested_at timestamp with time zone,
    retry_of text,
    CONSTRAINT agent_turn_requests_capabilities_check CHECK ((jsonb_typeof(capabilities) = 'array'::text)),
    CONSTRAINT agent_turn_requests_digest_check CHECK ((digest ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT agent_turn_requests_id_check CHECK (((id <> ''::text) AND (octet_length(id) <= 256))),
    CONSTRAINT agent_turn_requests_intent_check CHECK ((jsonb_typeof(intent) = 'object'::text)),
    CONSTRAINT agent_turn_requests_retry_of_check CHECK ((retry_of <> id)),
    CONSTRAINT agent_turn_requests_route_check CHECK ((route <> ''::text))
);

CREATE TABLE public.agent_turn_result_receipts (
    result_job_id uuid NOT NULL,
    agent_turn_id uuid NOT NULL,
    execution_epoch bigint NOT NULL,
    receipt_id text NOT NULL,
    result_job_attempt_number integer NOT NULL,
    consumed_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT agent_turn_result_receipts_receipt_id_check CHECK (((receipt_id <> ''::text) AND (octet_length(receipt_id) <= 256))),
    CONSTRAINT agent_turn_result_receipts_result_job_attempt_number_check CHECK ((result_job_attempt_number > 0))
);

CREATE TABLE public.agent_turn_results (
    agent_turn_id uuid NOT NULL,
    execution_epoch bigint NOT NULL,
    route text NOT NULL,
    result_job_id uuid NOT NULL,
    execution_job_id uuid,
    execution_job_attempt_number integer,
    execution_job_lease_owner text,
    execution_job_lease_token uuid,
    execution_owner_id text,
    execution_owner_token_sha256 bytea,
    technical jsonb NOT NULL,
    digest bytea NOT NULL,
    published_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    recovery_job_id uuid,
    recovery_job_kind text,
    recovery_job_attempt_number integer,
    recovery_job_lease_owner text,
    recovery_job_lease_token uuid,
    CONSTRAINT agent_turn_results_digest_check CHECK ((octet_length(digest) = 32)),
    CONSTRAINT agent_turn_results_execution_epoch_check CHECK ((execution_epoch > 0)),
    CONSTRAINT agent_turn_results_execution_job_attempt_number_check CHECK ((execution_job_attempt_number > 0)),
    CONSTRAINT agent_turn_results_execution_job_lease_owner_check CHECK ((execution_job_lease_owner <> ''::text)),
    CONSTRAINT agent_turn_results_execution_owner_id_check CHECK ((execution_owner_id <> ''::text)),
    CONSTRAINT agent_turn_results_execution_owner_token_sha256_check CHECK ((octet_length(execution_owner_token_sha256) = 32)),
    CONSTRAINT agent_turn_results_execution_shape_check CHECK ((((execution_job_id IS NOT NULL) AND (execution_job_attempt_number IS NOT NULL) AND (execution_job_lease_owner IS NOT NULL) AND (execution_job_lease_token IS NOT NULL) AND (execution_owner_id IS NOT NULL) AND (execution_owner_token_sha256 IS NOT NULL)) OR ((execution_job_id IS NULL) AND (execution_job_attempt_number IS NULL) AND (execution_job_lease_owner IS NULL) AND (execution_job_lease_token IS NULL) AND (execution_owner_id IS NULL) AND (execution_owner_token_sha256 IS NULL) AND (recovery_job_id IS NULL) AND (COALESCE((technical ->> 'prompt_error'::text), ''::text) = 'CANCELLATION'::text)))),
    CONSTRAINT agent_turn_results_recovery_shape_check CHECK ((((recovery_job_id IS NULL) AND (recovery_job_kind IS NULL) AND (recovery_job_attempt_number IS NULL) AND (recovery_job_lease_owner IS NULL) AND (recovery_job_lease_token IS NULL)) OR ((recovery_job_id IS NOT NULL) AND (recovery_job_kind = ANY (ARRAY['STOP_STALE_RUNTIME'::text, 'RECONCILE_AGENT_TURN_MUTATIONS'::text])) AND (recovery_job_attempt_number > 0) AND (recovery_job_lease_owner <> ''::text) AND (recovery_job_lease_token IS NOT NULL)))),
    CONSTRAINT agent_turn_results_route_check CHECK ((route <> ''::text)),
    CONSTRAINT agent_turn_results_technical_check CHECK ((jsonb_typeof(technical) = 'object'::text))
);

CREATE TABLE public.agent_turn_slots (
    agent_turn_id uuid NOT NULL,
    agent_session_id uuid NOT NULL,
    execution_epoch bigint NOT NULL,
    control_revision bigint NOT NULL,
    owner_id text NOT NULL,
    owner_token uuid NOT NULL,
    lease_expires_at timestamp with time zone NOT NULL,
    acquired_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT agent_turn_slots_control_revision_check CHECK ((control_revision > 0)),
    CONSTRAINT agent_turn_slots_execution_epoch_check CHECK ((execution_epoch > 0)),
    CONSTRAINT agent_turn_slots_owner_id_check CHECK ((owner_id <> ''::text))
);

CREATE TABLE public.agent_turns (
    id uuid NOT NULL,
    agent_session_id uuid NOT NULL,
    turn_number bigint NOT NULL,
    execution_epoch bigint NOT NULL,
    status text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    control_revision bigint NOT NULL,
    owner_id text,
    owner_token uuid,
    leased_at timestamp with time zone,
    lease_expires_at timestamp with time zone,
    heartbeat_at timestamp with time zone,
    mutation_admission_open boolean DEFAULT false NOT NULL,
    mutation_admission_opened_at timestamp with time zone,
    mutation_admission_closed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    started_at timestamp with time zone,
    completed_at timestamp with time zone,
    outcome jsonb,
    last_error text,
    next_invocation_number bigint DEFAULT 1 NOT NULL,
    recovery_started_at timestamp with time zone,
    runtime_stop_required boolean DEFAULT false NOT NULL,
    runtime_stopped_at timestamp with time zone,
    recovery_settled_at timestamp with time zone,
    stop_runtime_job_id uuid,
    reconcile_mutations_job_id uuid,
    recovery_original_owner_id text,
    recovery_original_owner_token_sha256 bytea,
    recovery_continuation text,
    runtime_oom_resource_ref text,
    runtime_oom_exit_code integer,
    runtime_oom_observed_at timestamp with time zone,
    prompt_stop_reason text,
    prompt_error_class text,
    prompt_recorded_at timestamp with time zone,
    result_route text NOT NULL,
    lineage_root_turn_id uuid,
    CONSTRAINT agent_turns_active_check CHECK (((NOT active) OR (completed_at IS NULL))),
    CONSTRAINT agent_turns_control_revision_check CHECK ((control_revision > 0)),
    CONSTRAINT agent_turns_execution_epoch_check CHECK ((execution_epoch > 0)),
    CONSTRAINT agent_turns_lineage_root_turn_id_check CHECK ((lineage_root_turn_id <> id)),
    CONSTRAINT agent_turns_next_invocation_number_check CHECK ((next_invocation_number > 0)),
    CONSTRAINT agent_turns_owner_check CHECK ((((owner_id IS NULL) AND (owner_token IS NULL) AND (leased_at IS NULL) AND (lease_expires_at IS NULL)) OR ((owner_id IS NOT NULL) AND (owner_token IS NOT NULL) AND (leased_at IS NOT NULL) AND (lease_expires_at IS NOT NULL)))),
    CONSTRAINT agent_turns_prompt_error_class_check CHECK ((prompt_error_class = ANY (ARRAY['FAILURE'::text, 'DEADLINE'::text, 'CANCELLATION'::text, 'INVALID_RESPONSE'::text, 'SUBSCRIPTION_QUOTA'::text, 'SUBSCRIPTION_AUTH'::text, 'SUBSCRIPTION_CONFIGURATION'::text]))),
    CONSTRAINT agent_turns_prompt_evidence_shape_check CHECK ((((prompt_recorded_at IS NULL) AND (prompt_stop_reason IS NULL) AND (prompt_error_class IS NULL)) OR ((prompt_recorded_at IS NOT NULL) AND (((prompt_stop_reason IS NOT NULL) AND (prompt_error_class IS NULL)) OR ((prompt_stop_reason IS NULL) AND (prompt_error_class IS NOT NULL)))))),
    CONSTRAINT agent_turns_prompt_stop_reason_check CHECK ((prompt_stop_reason = ANY (ARRAY['completed'::text, 'limit_reached'::text, 'aborted'::text]))),
    CONSTRAINT agent_turns_recovery_barrier_check CHECK ((((recovery_started_at IS NULL) AND (NOT runtime_stop_required) AND (runtime_stopped_at IS NULL) AND (recovery_settled_at IS NULL) AND (stop_runtime_job_id IS NULL) AND (reconcile_mutations_job_id IS NULL) AND (recovery_original_owner_id IS NULL) AND (recovery_original_owner_token_sha256 IS NULL) AND (recovery_continuation IS NULL)) OR ((recovery_started_at IS NOT NULL) AND runtime_stop_required AND (stop_runtime_job_id IS NOT NULL) AND (recovery_continuation IS NOT NULL) AND ((recovery_settled_at IS NULL) OR (runtime_stopped_at IS NOT NULL)) AND (recovery_original_owner_id IS NOT NULL) AND (recovery_original_owner_id <> ''::text) AND (octet_length(recovery_original_owner_token_sha256) = 32)))),
    CONSTRAINT agent_turns_recovery_continuation_check CHECK ((recovery_continuation = ANY (ARRAY['PENDING_RESULT'::text, 'RESULT_CONSUMED'::text]))),
    CONSTRAINT agent_turns_result_route_check CHECK ((result_route <> ''::text)),
    CONSTRAINT agent_turns_runtime_oom_evidence_check CHECK ((((runtime_oom_resource_ref IS NULL) AND (runtime_oom_exit_code IS NULL) AND (runtime_oom_observed_at IS NULL)) OR ((runtime_oom_resource_ref IS NOT NULL) AND ((length(runtime_oom_resource_ref) >= 1) AND (length(runtime_oom_resource_ref) <= 128)) AND (runtime_oom_exit_code IS NOT NULL) AND (runtime_oom_exit_code >= 0) AND (runtime_oom_observed_at IS NOT NULL)))),
    CONSTRAINT agent_turns_status_check CHECK ((status = ANY (ARRAY['QUEUED'::text, 'STARTING'::text, 'RUNNING'::text, 'CANCELLING'::text, 'SETTLING'::text, 'RECONCILING'::text, 'SUCCEEDED'::text, 'FAILED'::text, 'INTERRUPTED'::text, 'TIMED_OUT'::text]))),
    CONSTRAINT agent_turns_turn_number_check CHECK ((turn_number > 0))
);

CREATE TABLE public.execution_backend_binding (
    singleton boolean DEFAULT true NOT NULL,
    family text NOT NULL,
    contract_version integer NOT NULL,
    namespace text NOT NULL,
    CONSTRAINT execution_backend_binding_contract_version_check CHECK ((contract_version > 0)),
    CONSTRAINT execution_backend_binding_family_check CHECK (((family <> ''::text) AND (family = btrim(family)))),
    CONSTRAINT execution_backend_binding_namespace_check CHECK (((namespace <> ''::text) AND (namespace = btrim(namespace)))),
    CONSTRAINT execution_backend_binding_singleton_check CHECK (singleton)
);

CREATE TABLE public.execution_reservations (
    agent_turn_id uuid NOT NULL,
    execution_epoch bigint NOT NULL,
    identity jsonb NOT NULL,
    specification_sha256 text,
    dispatch_phase text DEFAULT 'reserved'::text NOT NULL,
    setup_resource_ref text,
    setup_settled boolean DEFAULT false NOT NULL,
    resource_ref text,
    creation_settled boolean DEFAULT false NOT NULL,
    revoked boolean DEFAULT false NOT NULL,
    preparation_only_cleanup boolean DEFAULT false NOT NULL,
    CONSTRAINT execution_reservations_check CHECK (((specification_sha256 IS NOT NULL) OR revoked)),
    CONSTRAINT execution_reservations_check1 CHECK (((resource_ref IS NULL) OR (dispatch_phase = 'main'::text))),
    CONSTRAINT execution_reservations_check2 CHECK (((setup_resource_ref IS NULL) OR (dispatch_phase = ANY (ARRAY['setup'::text, 'main'::text])))),
    CONSTRAINT execution_reservations_check3 CHECK (((dispatch_phase <> 'main'::text) OR (setup_resource_ref IS NULL) OR setup_settled)),
    CONSTRAINT execution_reservations_dispatch_phase_check CHECK ((dispatch_phase = ANY (ARRAY['reserved'::text, 'setup'::text, 'main'::text]))),
    CONSTRAINT execution_reservations_execution_epoch_check CHECK ((execution_epoch > 0)),
    CONSTRAINT execution_reservations_specification_sha256_check CHECK ((specification_sha256 ~ '^[0-9a-f]{64}$'::text))
);

CREATE TABLE public.job_attempts (
    job_id uuid NOT NULL,
    attempt_number integer NOT NULL,
    lease_owner text NOT NULL,
    lease_token uuid NOT NULL,
    status text NOT NULL,
    leased_at timestamp with time zone NOT NULL,
    lease_expires_at timestamp with time zone NOT NULL,
    heartbeat_at timestamp with time zone,
    finished_at timestamp with time zone,
    retryable boolean,
    result jsonb,
    last_error text,
    CONSTRAINT job_attempts_attempt_number_check CHECK ((attempt_number > 0)),
    CONSTRAINT job_attempts_finished_check CHECK ((((status = 'LEASED'::text) AND (finished_at IS NULL)) OR ((status <> 'LEASED'::text) AND (finished_at IS NOT NULL)))),
    CONSTRAINT job_attempts_lease_owner_check CHECK ((lease_owner <> ''::text)),
    CONSTRAINT job_attempts_outcome_check CHECK ((((status = 'LEASED'::text) AND (retryable IS NULL) AND (result IS NULL) AND (last_error IS NULL)) OR ((status = 'SUCCEEDED'::text) AND (retryable IS NULL) AND (result IS NOT NULL) AND (last_error IS NULL)) OR ((status = ANY (ARRAY['FAILED'::text, 'EXPIRED'::text])) AND (retryable IS NOT NULL) AND (result IS NULL) AND (last_error IS NOT NULL)))),
    CONSTRAINT job_attempts_status_check CHECK ((status = ANY (ARRAY['LEASED'::text, 'SUCCEEDED'::text, 'FAILED'::text, 'EXPIRED'::text])))
);

CREATE TABLE public.jobs (
    id uuid NOT NULL,
    queue text DEFAULT 'default'::text NOT NULL,
    kind text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'AVAILABLE'::text NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    available_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    max_attempts integer NOT NULL,
    idempotency_key text,
    agent_participant_id uuid,
    agent_session_id uuid,
    agent_turn_id uuid,
    execution_epoch bigint,
    lease_owner text,
    lease_token uuid,
    leased_at timestamp with time zone,
    lease_expires_at timestamp with time zone,
    heartbeat_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    completed_at timestamp with time zone,
    last_error text,
    enqueue_delay_microseconds bigint DEFAULT 0 NOT NULL,
    result jsonb,
    retention_generation_id uuid,
    CONSTRAINT jobs_attempt_count_check CHECK ((attempt_count >= 0)),
    CONSTRAINT jobs_attempt_limit_check CHECK ((attempt_count <= max_attempts)),
    CONSTRAINT jobs_enqueue_delay_microseconds_check CHECK ((enqueue_delay_microseconds >= 0)),
    CONSTRAINT jobs_kind_check CHECK ((kind <> ''::text)),
    CONSTRAINT jobs_lease_check CHECK ((((status = 'LEASED'::text) AND (lease_owner IS NOT NULL) AND (lease_token IS NOT NULL) AND (leased_at IS NOT NULL) AND (lease_expires_at IS NOT NULL)) OR ((status <> 'LEASED'::text) AND (lease_owner IS NULL) AND (lease_token IS NULL) AND (leased_at IS NULL) AND (lease_expires_at IS NULL)))),
    CONSTRAINT jobs_max_attempts_check CHECK ((max_attempts > 0)),
    CONSTRAINT jobs_queue_check CHECK ((queue <> ''::text)),
    CONSTRAINT jobs_result_check CHECK (((result IS NULL) OR (status = 'SUCCEEDED'::text))),
    CONSTRAINT jobs_scope_hierarchy_check CHECK ((((agent_turn_id IS NULL) OR (agent_session_id IS NOT NULL)) AND ((agent_session_id IS NULL) OR (agent_participant_id IS NOT NULL)))),
    CONSTRAINT jobs_status_check CHECK ((status = ANY (ARRAY['AVAILABLE'::text, 'LEASED'::text, 'SUCCEEDED'::text, 'FAILED'::text, 'CANCELLED'::text])))
);

CREATE TABLE public.participant_retention_generations (
    id uuid NOT NULL,
    retention_token text NOT NULL,
    retention_deadline timestamp with time zone NOT NULL,
    status text NOT NULL,
    collection_job_id uuid NOT NULL,
    authorized_attempt_number integer,
    authorized_lease_owner text,
    authorized_lease_token uuid,
    authorized_at timestamp with time zone,
    collected_at timestamp with time zone,
    cancelled_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    owner_kind text NOT NULL,
    owner_id text NOT NULL,
    CONSTRAINT participant_retention_generations_attempt_number_check CHECK ((authorized_attempt_number > 0)),
    CONSTRAINT participant_retention_generations_authorization_check CHECK ((((status = ANY (ARRAY['SCHEDULED'::text, 'CANCELLED'::text])) AND (authorized_attempt_number IS NULL) AND (authorized_lease_owner IS NULL) AND (authorized_lease_token IS NULL) AND (authorized_at IS NULL)) OR ((status = ANY (ARRAY['COLLECTING'::text, 'COLLECTED'::text])) AND (authorized_attempt_number IS NOT NULL) AND (authorized_lease_owner IS NOT NULL) AND (authorized_lease_token IS NOT NULL) AND (authorized_at IS NOT NULL)))),
    CONSTRAINT participant_retention_generations_authorized_lease_owner_check CHECK ((authorized_lease_owner <> ''::text)),
    CONSTRAINT participant_retention_generations_retention_token_check CHECK ((retention_token <> ''::text)),
    CONSTRAINT participant_retention_generations_status_check CHECK ((status = ANY (ARRAY['SCHEDULED'::text, 'COLLECTING'::text, 'COLLECTED'::text, 'CANCELLED'::text]))),
    CONSTRAINT participant_retention_generations_outcome_check CHECK ((((status = ANY (ARRAY['SCHEDULED'::text, 'COLLECTING'::text])) AND (collected_at IS NULL) AND (cancelled_at IS NULL)) OR ((status = 'COLLECTED'::text) AND (collected_at IS NOT NULL) AND (cancelled_at IS NULL)) OR ((status = 'CANCELLED'::text) AND (collected_at IS NULL) AND (cancelled_at IS NOT NULL)))),
    CONSTRAINT participant_retention_generations_owner_id_check CHECK (((owner_id <> ''::text) AND (octet_length(owner_id) <= 256))),
    CONSTRAINT participant_retention_generations_owner_kind_check CHECK ((owner_kind ~ '^[a-z][a-z0-9_-]{0,63}$'::text))
);

CREATE TABLE public.participant_retention_targets (
    retention_generation_id uuid NOT NULL,
    agent_participant_id uuid NOT NULL,
    session_id uuid,
    runtime_state_path text NOT NULL,
    runtime_image_digest text NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT participant_retention_targets_runtime_image_digest_check CHECK ((runtime_image_digest <> ''::text)),
    CONSTRAINT participant_retention_targets_runtime_state_path_check CHECK ((runtime_state_path <> ''::text))
);

CREATE TABLE public.pi_runtime_profile_compatibility_results (
    qualification_key text NOT NULL,
    result jsonb NOT NULL,
    result_sha256 bytea NOT NULL,
    recorded_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT pi_runtime_profile_compatibility_result_qualification_key_check CHECK ((qualification_key ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT pi_runtime_profile_compatibility_results_result_check CHECK ((jsonb_typeof(result) = 'object'::text)),
    CONSTRAINT pi_runtime_profile_compatibility_results_result_sha256_check CHECK ((octet_length(result_sha256) = 32))
);

CREATE TABLE public.retained_runtime_states (
    agent_participant_id uuid NOT NULL,
    format text NOT NULL,
    metadata jsonb NOT NULL,
    initialized boolean DEFAULT false NOT NULL,
    CONSTRAINT retained_runtime_states_metadata_check CHECK ((jsonb_typeof(metadata) = 'object'::text))
);

CREATE TABLE public.runtime_profile_contracts (
    content_sha256 text NOT NULL,
    contract jsonb NOT NULL,
    CONSTRAINT runtime_profile_contracts_content_sha256_check CHECK ((content_sha256 ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT runtime_profile_contracts_contract_check CHECK ((jsonb_typeof(contract) = 'object'::text))
);

CREATE TABLE public.tool_invocations (
    id uuid NOT NULL,
    agent_turn_id uuid NOT NULL,
    execution_epoch bigint NOT NULL,
    invocation_number bigint NOT NULL,
    tool_name text NOT NULL,
    kind text NOT NULL,
    state text NOT NULL,
    idempotency_key text,
    request jsonb DEFAULT '{}'::jsonb NOT NULL,
    result jsonb,
    external_service text,
    external_resource_id text,
    expected_sha text,
    admitted_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    duration_ms bigint,
    last_error text,
    operation_id text,
    history_publication boolean DEFAULT false NOT NULL,
    proposed_sha text,
    CONSTRAINT tool_invocations_duration_ms_check CHECK ((duration_ms >= 0)),
    CONSTRAINT tool_invocations_execution_epoch_check CHECK ((execution_epoch > 0)),
    CONSTRAINT tool_invocations_history_publication_check CHECK (((NOT history_publication) OR ((kind = 'MUTATION'::text) AND (tool_name = 'publish_changes'::text)))),
    CONSTRAINT tool_invocations_invocation_number_check CHECK ((invocation_number > 0)),
    CONSTRAINT tool_invocations_kind_check CHECK ((kind = ANY (ARRAY['READ'::text, 'MUTATION'::text]))),
    CONSTRAINT tool_invocations_proposed_publication_sha_check CHECK (((proposed_sha IS NULL) OR (history_publication AND (tool_name = 'publish_changes'::text) AND ((proposed_sha ~ '^[0-9a-f]{40}$'::text) OR (proposed_sha ~ '^[0-9a-f]{64}$'::text))))),
    CONSTRAINT tool_invocations_state_check CHECK ((state = ANY (ARRAY['RESERVED'::text, 'IN_FLIGHT'::text, 'UNKNOWN'::text, 'SUCCEEDED'::text, 'FAILED'::text, 'RECONCILING'::text]))),
    CONSTRAINT tool_invocations_tool_name_check CHECK ((tool_name <> ''::text))
);

CREATE TABLE public.webhook_deliveries (
    delivery_id uuid NOT NULL,
    event_name text NOT NULL,
    action text,
    repository_id bigint,
    repository_owner text,
    repository_name text,
    issue_id bigint,
    issue_number bigint,
    headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    payload bytea NOT NULL,
    status text DEFAULT 'PENDING'::text NOT NULL,
    attempt_count integer DEFAULT 0 NOT NULL,
    claim_owner text,
    claim_token uuid,
    claimed_at timestamp with time zone,
    lease_expires_at timestamp with time zone,
    received_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    processed_at timestamp with time zone,
    last_error text,
    max_attempts integer DEFAULT 3 NOT NULL,
    retry_at timestamp with time zone,
    CONSTRAINT webhook_deliveries_attempt_count_check CHECK ((attempt_count >= 0)),
    CONSTRAINT webhook_deliveries_attempt_limit_check CHECK (((max_attempts IS NOT NULL) AND (max_attempts > 0) AND (attempt_count <= max_attempts))),
    CONSTRAINT webhook_deliveries_claim_check CHECK ((((claim_owner IS NULL) AND (claim_token IS NULL) AND (claimed_at IS NULL) AND (lease_expires_at IS NULL)) OR ((claim_owner IS NOT NULL) AND (claim_token IS NOT NULL) AND (claimed_at IS NOT NULL) AND (lease_expires_at IS NOT NULL)))),
    CONSTRAINT webhook_deliveries_event_name_check CHECK ((event_name <> ''::text)),
    CONSTRAINT webhook_deliveries_issue_id_check CHECK ((issue_id > 0)),
    CONSTRAINT webhook_deliveries_issue_identity_check CHECK ((((issue_id IS NULL) AND (issue_number IS NULL)) OR ((issue_id IS NOT NULL) AND (issue_number IS NOT NULL)))),
    CONSTRAINT webhook_deliveries_issue_number_check CHECK ((issue_number > 0)),
    CONSTRAINT webhook_deliveries_repository_id_check CHECK ((repository_id > 0)),
    CONSTRAINT webhook_deliveries_repository_name_check CHECK ((repository_name <> ''::text)),
    CONSTRAINT webhook_deliveries_repository_owner_check CHECK ((repository_owner <> ''::text)),
    CONSTRAINT webhook_deliveries_retry_at_check CHECK (((retry_at IS NULL) OR (status = 'PENDING'::text))),
    CONSTRAINT webhook_deliveries_status_check CHECK ((status = ANY (ARRAY['PENDING'::text, 'PROCESSING'::text, 'PROCESSED'::text, 'IGNORED'::text, 'FAILED'::text])))
);

CREATE TABLE public.work_item_collaboration (
    owner_kind text NOT NULL,
    owner_id text NOT NULL,
    channel_provider text NOT NULL,
    channel_id text NOT NULL,
    state jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT work_item_collaboration_channel_id_check CHECK (((channel_id <> ''::text) AND (octet_length(channel_id) <= 256))),
    CONSTRAINT work_item_collaboration_channel_provider_check CHECK (((channel_provider <> ''::text) AND (octet_length(channel_provider) <= 64))),
    CONSTRAINT work_item_collaboration_owner_id_check CHECK (((owner_id <> ''::text) AND (octet_length(owner_id) <= 256))),
    CONSTRAINT work_item_collaboration_owner_kind_check CHECK ((owner_kind ~ '^[a-z][a-z0-9_-]{0,63}$'::text)),
    CONSTRAINT work_item_collaboration_state_check CHECK ((jsonb_typeof(state) = 'object'::text))
);

CREATE TABLE public.workspace_captures (
    agent_turn_id uuid NOT NULL,
    execution_epoch bigint NOT NULL,
    purpose text NOT NULL,
    operation_id text NOT NULL,
    request jsonb NOT NULL,
    sha256 text NOT NULL,
    sealed_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT workspace_captures_execution_epoch_check CHECK ((execution_epoch > 0)),
    CONSTRAINT workspace_captures_operation_id_check CHECK (((octet_length(operation_id) >= 1) AND (octet_length(operation_id) <= 256))),
    CONSTRAINT workspace_captures_purpose_check CHECK ((purpose = ANY (ARRAY['publication'::text, 'terminal'::text]))),
    CONSTRAINT workspace_captures_request_check CHECK ((jsonb_typeof(request) = 'object'::text)),
    CONSTRAINT workspace_captures_sha256_check CHECK ((sha256 ~ '^[0-9a-f]{64}$'::text))
);

ALTER TABLE ONLY public.agent_participants
    ADD CONSTRAINT agent_participants_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.agent_sessions
    ADD CONSTRAINT agent_sessions_agent_participant_id_session_number_key UNIQUE (agent_participant_id, session_number);

ALTER TABLE ONLY public.agent_sessions
    ADD CONSTRAINT agent_sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.agent_turn_requests
    ADD CONSTRAINT agent_turn_requests_agent_turn_id_key UNIQUE (agent_turn_id);

ALTER TABLE ONLY public.agent_turn_requests
    ADD CONSTRAINT agent_turn_requests_id_agent_session_id_key UNIQUE (id, agent_session_id);

ALTER TABLE ONLY public.agent_turn_requests
    ADD CONSTRAINT agent_turn_requests_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.agent_turn_result_receipts
    ADD CONSTRAINT agent_turn_result_receipts_pkey PRIMARY KEY (result_job_id);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_agent_turn_id_execution_epoch_result_job_key UNIQUE (agent_turn_id, execution_epoch, result_job_id);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_execution_job_id_key UNIQUE (execution_job_id);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_pkey PRIMARY KEY (agent_turn_id, execution_epoch);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_result_job_id_key UNIQUE (result_job_id);

ALTER TABLE ONLY public.agent_turn_slots
    ADD CONSTRAINT agent_turn_slots_owner_token_key UNIQUE (owner_token);

ALTER TABLE ONLY public.agent_turn_slots
    ADD CONSTRAINT agent_turn_slots_pkey PRIMARY KEY (agent_turn_id);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_agent_session_id_execution_epoch_key UNIQUE (agent_session_id, execution_epoch);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_agent_session_id_turn_number_key UNIQUE (agent_session_id, turn_number);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_id_agent_session_id_key UNIQUE (id, agent_session_id);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_id_execution_epoch_key UNIQUE (id, execution_epoch);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.participant_retention_generations
    ADD CONSTRAINT participant_retention_generations_collection_job_id_key UNIQUE (collection_job_id);

ALTER TABLE ONLY public.participant_retention_generations
    ADD CONSTRAINT participant_retention_generations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.participant_retention_targets
    ADD CONSTRAINT participant_retention_targets_identity_key UNIQUE NULLS NOT DISTINCT (retention_generation_id, agent_participant_id, session_id);

ALTER TABLE ONLY public.execution_backend_binding
    ADD CONSTRAINT execution_backend_binding_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY public.execution_reservations
    ADD CONSTRAINT execution_reservations_pkey PRIMARY KEY (agent_turn_id, execution_epoch);

ALTER TABLE ONLY public.job_attempts
    ADD CONSTRAINT job_attempts_lease_token_key UNIQUE (lease_token);

ALTER TABLE ONLY public.job_attempts
    ADD CONSTRAINT job_attempts_pkey PRIMARY KEY (job_id, attempt_number);

ALTER TABLE ONLY public.jobs
    ADD CONSTRAINT jobs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.pi_runtime_profile_compatibility_results
    ADD CONSTRAINT pi_runtime_profile_compatibility_results_pkey PRIMARY KEY (qualification_key);

ALTER TABLE ONLY public.retained_runtime_states
    ADD CONSTRAINT retained_runtime_states_pkey PRIMARY KEY (agent_participant_id);

ALTER TABLE ONLY public.runtime_profile_contracts
    ADD CONSTRAINT runtime_profile_contracts_pkey PRIMARY KEY (content_sha256);

ALTER TABLE ONLY public.tool_invocations
    ADD CONSTRAINT tool_invocations_agent_turn_id_invocation_number_key UNIQUE (agent_turn_id, invocation_number);

ALTER TABLE ONLY public.tool_invocations
    ADD CONSTRAINT tool_invocations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_pkey PRIMARY KEY (delivery_id);

ALTER TABLE ONLY public.work_item_collaboration
    ADD CONSTRAINT work_item_collaboration_pkey PRIMARY KEY (owner_kind, owner_id);

ALTER TABLE ONLY public.workspace_captures
    ADD CONSTRAINT workspace_captures_pkey PRIMARY KEY (agent_turn_id, execution_epoch, purpose, operation_id);

CREATE UNIQUE INDEX agent_participants_live_runtime_state_path_idx ON public.agent_participants USING btree (runtime_state_path) WHERE (state_deleted_at IS NULL);

CREATE INDEX agent_participants_owner_idx ON public.agent_participants USING btree (owner_kind, owner_id);

CREATE UNIQUE INDEX agent_sessions_current_idx ON public.agent_sessions USING btree (agent_participant_id) WHERE (status = ANY (ARRAY['CREATING'::text, 'ACTIVE'::text, 'RETAINED'::text]));

CREATE UNIQUE INDEX agent_sessions_human_prompt_token_idx ON public.agent_sessions USING btree (human_prompt_token) WHERE (human_prompt_token IS NOT NULL);

CREATE UNIQUE INDEX agent_sessions_id_participant_idx ON public.agent_sessions USING btree (id, agent_participant_id);

CREATE UNIQUE INDEX agent_sessions_runtime_identifier_idx ON public.agent_sessions USING btree (runtime_session_id) WHERE (runtime_session_id IS NOT NULL);

CREATE INDEX agent_turn_slots_live_idx ON public.agent_turn_slots USING btree (lease_expires_at, agent_turn_id);

CREATE INDEX agent_turns_expired_lease_idx ON public.agent_turns USING btree (lease_expires_at) WHERE (active AND (lease_expires_at IS NOT NULL));

CREATE UNIQUE INDEX agent_turns_id_session_epoch_idx ON public.agent_turns USING btree (id, agent_session_id, execution_epoch);

CREATE INDEX agent_turns_lineage_root_idx ON public.agent_turns USING btree (lineage_root_turn_id) WHERE (lineage_root_turn_id IS NOT NULL);

CREATE UNIQUE INDEX agent_turns_one_active_idx ON public.agent_turns USING btree (agent_session_id) WHERE active;

CREATE INDEX agent_turns_unsettled_recovery_idx ON public.agent_turns USING btree (agent_session_id, recovery_started_at) WHERE ((recovery_started_at IS NOT NULL) AND (recovery_settled_at IS NULL));

CREATE INDEX participant_retention_targets_generation_idx ON public.participant_retention_targets USING btree (retention_generation_id, runtime_state_path, session_id);

CREATE INDEX job_attempts_live_lease_idx ON public.job_attempts USING btree (lease_expires_at, job_id) WHERE (status = 'LEASED'::text);

CREATE UNIQUE INDEX jobs_agent_turn_execution_idx ON public.jobs USING btree (agent_turn_id, execution_epoch) WHERE (kind = 'RUN_AGENT_TURN'::text);

CREATE UNIQUE INDEX jobs_agent_turn_recovery_kind_idx ON public.jobs USING btree (agent_turn_id, execution_epoch, kind) WHERE (kind = ANY (ARRAY['STOP_STALE_RUNTIME'::text, 'RECONCILE_AGENT_TURN_MUTATIONS'::text]));

CREATE INDEX jobs_available_idx ON public.jobs USING btree (queue, priority DESC, available_at, id) WHERE (status = 'AVAILABLE'::text);

CREATE INDEX jobs_available_kind_idx ON public.jobs USING btree (queue, kind, priority DESC, available_at, id) WHERE (status = 'AVAILABLE'::text);

CREATE INDEX jobs_expired_lease_idx ON public.jobs USING btree (lease_expires_at) WHERE (status = 'LEASED'::text);

CREATE UNIQUE INDEX jobs_idempotency_idx ON public.jobs USING btree (idempotency_key) WHERE (idempotency_key IS NOT NULL);

CREATE UNIQUE INDEX jobs_retention_generation_idx ON public.jobs USING btree (retention_generation_id) WHERE (retention_generation_id IS NOT NULL);

CREATE UNIQUE INDEX participant_retention_generations_token_idx ON public.participant_retention_generations USING btree (owner_kind, owner_id, retention_token);

CREATE UNIQUE INDEX tool_invocations_idempotency_idx ON public.tool_invocations USING btree (agent_turn_id, execution_epoch, tool_name, idempotency_key) WHERE (idempotency_key IS NOT NULL);

CREATE UNIQUE INDEX tool_invocations_operation_id_idx ON public.tool_invocations USING btree (agent_turn_id, tool_name, operation_id) WHERE ((kind = 'MUTATION'::text) AND (operation_id IS NOT NULL));

CREATE INDEX tool_invocations_unsettled_mutations_idx ON public.tool_invocations USING btree (agent_turn_id, execution_epoch, state) WHERE ((kind = 'MUTATION'::text) AND (state = ANY (ARRAY['RESERVED'::text, 'IN_FLIGHT'::text, 'UNKNOWN'::text, 'RECONCILING'::text])));

CREATE INDEX webhook_deliveries_claimable_idx ON public.webhook_deliveries USING btree (status, lease_expires_at, received_at) WHERE (status = ANY (ARRAY['PENDING'::text, 'PROCESSING'::text]));

CREATE INDEX webhook_deliveries_repository_issue_idx ON public.webhook_deliveries USING btree (repository_id, issue_id, received_at DESC) WHERE (issue_id IS NOT NULL);

CREATE UNIQUE INDEX work_item_collaboration_channel_idx ON public.work_item_collaboration USING btree (channel_provider, channel_id);

CREATE UNIQUE INDEX work_item_collaboration_owner_id_idx ON public.work_item_collaboration USING btree (owner_id);

CREATE TRIGGER agent_participants_binding_immutable BEFORE UPDATE ON public.agent_participants FOR EACH ROW EXECUTE FUNCTION public.protect_agent_participant_binding();

CREATE TRIGGER agent_sessions_one_human_controlled_per_owner BEFORE INSERT OR UPDATE OF control_owner, status ON public.agent_sessions FOR EACH ROW EXECUTE FUNCTION public.enforce_one_human_controlled_session_per_owner();

CREATE TRIGGER execution_backend_binding_immutable BEFORE DELETE OR UPDATE ON public.execution_backend_binding FOR EACH ROW EXECUTE FUNCTION public.protect_execution_backend_binding();

CREATE TRIGGER execution_preparation_only_cleanup_immutable BEFORE DELETE OR UPDATE ON public.execution_reservations FOR EACH ROW EXECUTE FUNCTION public.protect_preparation_only_cleanup_proof();

CREATE TRIGGER participant_state_binding AFTER INSERT ON public.agent_participants FOR EACH ROW EXECUTE FUNCTION public.initialize_participant_state_binding();

CREATE TRIGGER pi_runtime_profile_compatibility_results_immutable BEFORE DELETE OR UPDATE ON public.pi_runtime_profile_compatibility_results FOR EACH ROW EXECUTE FUNCTION public.reject_runtime_profile_compatibility_result_mutation();

CREATE TRIGGER retained_state_binding_immutable BEFORE UPDATE ON public.retained_runtime_states FOR EACH ROW EXECUTE FUNCTION public.protect_retained_state_binding();

CREATE TRIGGER runtime_profile_contracts_immutable BEFORE DELETE OR UPDATE ON public.runtime_profile_contracts FOR EACH ROW EXECUTE FUNCTION public.reject_runtime_profile_contract_mutation();

CREATE TRIGGER runtime_session_identity_immutable BEFORE UPDATE ON public.agent_sessions FOR EACH ROW EXECUTE FUNCTION public.protect_runtime_session_identity();

CREATE TRIGGER workspace_captures_immutable BEFORE DELETE OR UPDATE ON public.workspace_captures FOR EACH ROW EXECUTE FUNCTION public.reject_workspace_capture_mutation();

ALTER TABLE ONLY public.agent_sessions
    ADD CONSTRAINT agent_sessions_agent_participant_id_fkey FOREIGN KEY (agent_participant_id) REFERENCES public.agent_participants(id);

ALTER TABLE ONLY public.agent_turn_requests
    ADD CONSTRAINT agent_turn_requests_agent_session_id_fkey FOREIGN KEY (agent_session_id) REFERENCES public.agent_sessions(id);

ALTER TABLE ONLY public.agent_turn_requests
    ADD CONSTRAINT agent_turn_requests_agent_turn_id_fkey FOREIGN KEY (agent_turn_id) REFERENCES public.agent_turns(id);

ALTER TABLE ONLY public.agent_turn_requests
    ADD CONSTRAINT agent_turn_requests_retry_of_session_fkey FOREIGN KEY (retry_of, agent_session_id) REFERENCES public.agent_turn_requests(id, agent_session_id);

ALTER TABLE ONLY public.agent_turn_result_receipts
    ADD CONSTRAINT agent_turn_result_receipts_agent_turn_id_execution_epoch_r_fkey FOREIGN KEY (agent_turn_id, execution_epoch, result_job_id) REFERENCES public.agent_turn_results(agent_turn_id, execution_epoch, result_job_id);

ALTER TABLE ONLY public.agent_turn_result_receipts
    ADD CONSTRAINT agent_turn_result_receipts_result_job_id_result_job_attemp_fkey FOREIGN KEY (result_job_id, result_job_attempt_number) REFERENCES public.job_attempts(job_id, attempt_number);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_agent_turn_id_execution_epoch_fkey FOREIGN KEY (agent_turn_id, execution_epoch) REFERENCES public.agent_turns(id, execution_epoch);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_execution_job_id_execution_job_attempt__fkey FOREIGN KEY (execution_job_id, execution_job_attempt_number) REFERENCES public.job_attempts(job_id, attempt_number);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_recovery_attempt_fk FOREIGN KEY (recovery_job_id, recovery_job_attempt_number) REFERENCES public.job_attempts(job_id, attempt_number);

ALTER TABLE ONLY public.agent_turn_results
    ADD CONSTRAINT agent_turn_results_result_job_id_fkey FOREIGN KEY (result_job_id) REFERENCES public.jobs(id);

ALTER TABLE ONLY public.agent_turn_slots
    ADD CONSTRAINT agent_turn_slots_agent_session_id_fkey FOREIGN KEY (agent_session_id) REFERENCES public.agent_sessions(id);

ALTER TABLE ONLY public.agent_turn_slots
    ADD CONSTRAINT agent_turn_slots_turn_epoch_fk FOREIGN KEY (agent_turn_id, execution_epoch) REFERENCES public.agent_turns(id, execution_epoch);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_agent_session_id_fkey FOREIGN KEY (agent_session_id) REFERENCES public.agent_sessions(id);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_lineage_root_turn_id_fkey FOREIGN KEY (lineage_root_turn_id, agent_session_id) REFERENCES public.agent_turns(id, agent_session_id);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_reconcile_mutations_job_id_fkey FOREIGN KEY (reconcile_mutations_job_id) REFERENCES public.jobs(id);

ALTER TABLE ONLY public.agent_turns
    ADD CONSTRAINT agent_turns_stop_runtime_job_id_fkey FOREIGN KEY (stop_runtime_job_id) REFERENCES public.jobs(id);

ALTER TABLE ONLY public.participant_retention_generations
    ADD CONSTRAINT participant_retention_generations_collection_job_id_fkey FOREIGN KEY (collection_job_id) REFERENCES public.jobs(id) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY public.participant_retention_targets
    ADD CONSTRAINT participant_retention_targets_participant_fk FOREIGN KEY (agent_participant_id) REFERENCES public.agent_participants(id);

ALTER TABLE ONLY public.participant_retention_targets
    ADD CONSTRAINT participant_retention_targets_retention_generation_id_fkey FOREIGN KEY (retention_generation_id) REFERENCES public.participant_retention_generations(id);

ALTER TABLE ONLY public.participant_retention_targets
    ADD CONSTRAINT participant_retention_targets_session_fk FOREIGN KEY (session_id) REFERENCES public.agent_sessions(id);

ALTER TABLE ONLY public.job_attempts
    ADD CONSTRAINT job_attempts_job_id_fkey FOREIGN KEY (job_id) REFERENCES public.jobs(id);

ALTER TABLE ONLY public.jobs
    ADD CONSTRAINT jobs_agent_participant_id_fkey FOREIGN KEY (agent_participant_id) REFERENCES public.agent_participants(id);

ALTER TABLE ONLY public.jobs
    ADD CONSTRAINT jobs_agent_session_id_fkey FOREIGN KEY (agent_session_id) REFERENCES public.agent_sessions(id);

ALTER TABLE ONLY public.jobs
    ADD CONSTRAINT jobs_retention_generation_id_fkey FOREIGN KEY (retention_generation_id) REFERENCES public.participant_retention_generations(id) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY public.jobs
    ADD CONSTRAINT jobs_session_scope_fk FOREIGN KEY (agent_session_id, agent_participant_id) REFERENCES public.agent_sessions(id, agent_participant_id);

ALTER TABLE ONLY public.jobs
    ADD CONSTRAINT jobs_turn_epoch_fk FOREIGN KEY (agent_turn_id, execution_epoch) REFERENCES public.agent_turns(id, execution_epoch) MATCH FULL;

ALTER TABLE ONLY public.jobs
    ADD CONSTRAINT jobs_turn_scope_fk FOREIGN KEY (agent_turn_id, agent_session_id, execution_epoch) REFERENCES public.agent_turns(id, agent_session_id, execution_epoch);

ALTER TABLE ONLY public.retained_runtime_states
    ADD CONSTRAINT retained_runtime_states_agent_participant_id_fkey FOREIGN KEY (agent_participant_id) REFERENCES public.agent_participants(id);

ALTER TABLE ONLY public.workspace_captures
    ADD CONSTRAINT workspace_captures_agent_turn_id_execution_epoch_fkey FOREIGN KEY (agent_turn_id, execution_epoch) REFERENCES public.agent_turns(id, execution_epoch);

-- Configurable coordinator (phase-two V1, plan sections 3.2 and 3.13): provider-neutral
-- Definition snapshots and Work Item aggregates. They hold no foreign key into platform
-- tables: the coordinator is the platform owner, and the platform knows it only as one.

CREATE FUNCTION public.reject_coordinator_record_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    RAISE EXCEPTION '% records are immutable', TG_TABLE_NAME;
END;
$$;

CREATE TABLE public.coordinator_definition_snapshots (
    hash text NOT NULL,
    canonical bytea NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT coordinator_definition_snapshots_pkey PRIMARY KEY (hash),
    CONSTRAINT coordinator_definition_snapshots_hash_check CHECK ((hash ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT coordinator_definition_snapshots_content_check CHECK ((encode(sha256(canonical), 'hex'::text) = hash))
);

-- The exhaustion notice of an irreversible Job of a Turn request: the Job exhausted its attempts and keeps retrying, and the request's result consumer reports it once (decision 0074, phase-two V11).
CREATE TABLE public.agent_turn_job_exhaustions (
    job_id uuid NOT NULL,
    kind text NOT NULL,
    request_id text NOT NULL,
    route text NOT NULL,
    exhausted_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    acknowledged_at timestamp with time zone,
    report_tries integer DEFAULT 0 NOT NULL,
    report_not_before timestamp with time zone,
    CONSTRAINT agent_turn_job_exhaustions_pkey PRIMARY KEY (job_id),
    CONSTRAINT agent_turn_job_exhaustions_job_fkey FOREIGN KEY (job_id) REFERENCES public.jobs(id),
    CONSTRAINT agent_turn_job_exhaustions_request_fkey FOREIGN KEY (request_id) REFERENCES public.agent_turn_requests(id),
    CONSTRAINT agent_turn_job_exhaustions_kind_check CHECK ((kind = ANY (ARRAY['result_delivery'::text, 'runtime_stop'::text, 'mutation_reconciliation'::text]))),
    CONSTRAINT agent_turn_job_exhaustions_acknowledged_check CHECK (((acknowledged_at IS NULL) OR (acknowledged_at >= exhausted_at))),
    CONSTRAINT agent_turn_job_exhaustions_report_check CHECK (((report_tries >= 0) AND ((report_tries = 0) = (report_not_before IS NULL))))
);

CREATE INDEX agent_turn_job_exhaustions_pending_idx ON public.agent_turn_job_exhaustions USING btree (route, exhausted_at, job_id) WHERE (acknowledged_at IS NULL);

-- The repositories of the Work Items (UI-Q3), by the Code Host's identity of each, with its owner and name as the
-- latest intake named them. Intake creates a row on the repository's first use (UI-Q4).
CREATE TABLE public.code_repositories (
    id bigint NOT NULL,
    owner text NOT NULL,
    name text NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT code_repositories_pkey PRIMARY KEY (id),
    CONSTRAINT code_repositories_identity_check CHECK (((id > 0) AND (owner <> ''::text) AND (name <> ''::text)))
);

-- number is the n of the Work Item's reference W-<n>, from one sequence of the installation, which may leave gaps
-- (UI-Q2). A Work Item without a Workflow is allowed for a Work Item that is created in Omnigrex (UI-Q29).
CREATE TABLE public.coordinator_work_items (
    id text NOT NULL,
    number bigint GENERATED ALWAYS AS IDENTITY,
    repository_id bigint NOT NULL,
    workflow text,
    revision bigint NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT coordinator_work_items_pkey PRIMARY KEY (id),
    CONSTRAINT coordinator_work_items_number_key UNIQUE (number),
    CONSTRAINT coordinator_work_items_repository_fkey FOREIGN KEY (repository_id) REFERENCES public.code_repositories(id),
    CONSTRAINT coordinator_work_items_id_check CHECK (((id <> ''::text) AND (octet_length(id) <= 256))),
    CONSTRAINT coordinator_work_items_workflow_check CHECK ((workflow <> ''::text)),
    change_proposal jsonb,
    CONSTRAINT coordinator_work_items_revision_check CHECK ((revision > 0)),
    CONSTRAINT coordinator_work_items_change_proposal_check CHECK (((change_proposal IS NULL) OR (jsonb_typeof(change_proposal) = 'object'::text))),
    -- The projection job of the Work Item (phase-two V3, Q19): it projects the latest Attempt on the
    -- Issue apart from the ordered effect queue, so a FAILED effect never hides a Human Handoff.
    projection_requested bigint DEFAULT 0 NOT NULL,
    projection_projected bigint DEFAULT 0 NOT NULL,
    projection_tries integer DEFAULT 0 NOT NULL,
    projection_not_before timestamp with time zone,
    projection_claimed_until timestamp with time zone,
    projection_last_error text,
    projection_failed boolean DEFAULT false NOT NULL,
    -- The Work Item's lifecycle by its Issue (phase-two V7, Q12): closed when the Issue is closed,
    -- which ended the Work Item, and dormant once it is reopened, until its binding label, omnigrex:run,
    -- or a reactivating human trigger starts its next Attempt (phase-two V5, V7 r2 M6).
    closed boolean DEFAULT false NOT NULL,
    dormant boolean DEFAULT false NOT NULL,
    CONSTRAINT coordinator_work_items_lifecycle_check CHECK ((NOT (closed AND dormant))),
    CONSTRAINT coordinator_work_items_projection_check CHECK (((projection_projected >= 0) AND (projection_requested >= projection_projected) AND (projection_tries >= 0)))
);

CREATE INDEX coordinator_work_items_projection_idx ON public.coordinator_work_items USING btree (projection_not_before) WHERE ((projection_requested > projection_projected) AND (NOT projection_failed));

-- The revisions of a Work Item's title and description, the oldest first (UI-Q5): each holds both texts as they were
-- after it, who wrote it, and when. An author has a kind, a name, and the external ID of a GitHub account, its numeric
-- ID, '' for none (UI-Q18).
CREATE TABLE public.work_item_revisions (
    work_item_id text NOT NULL,
    "position" integer NOT NULL,
    title text NOT NULL,
    description text NOT NULL,
    author_kind text NOT NULL,
    author_name text NOT NULL,
    author_external_id text NOT NULL,
    written_at timestamp with time zone NOT NULL,
    CONSTRAINT work_item_revisions_pkey PRIMARY KEY (work_item_id, "position"),
    CONSTRAINT work_item_revisions_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT work_item_revisions_position_check CHECK (("position" >= 0)),
    CONSTRAINT work_item_revisions_title_check CHECK ((title <> ''::text)),
    CONSTRAINT work_item_revisions_author_check CHECK (((author_kind = ANY (ARRAY['OMNIGREX_USER'::text, 'GITHUB_USER'::text, 'OMNIGREX'::text, 'AGENT'::text, 'BOT'::text])) AND (author_name <> ''::text)))
);

CREATE TRIGGER work_item_revisions_immutable BEFORE DELETE OR UPDATE ON public.work_item_revisions FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_record_change();

-- The Linked Issue of a Work Item, unique by Work Item and by Issue (UI-Q15, Q27): the GitHub integration finds the
-- Work Item of an event by it. A Started Work Item's row is written when its Issue is recorded, before the Work Item
-- itself exists, so work_item_id names a Work Item that may still be created and is no foreign key.
CREATE TABLE public.work_item_linked_issues (
    work_item_id text NOT NULL,
    issue_id bigint NOT NULL,
    issue_number bigint NOT NULL,
    CONSTRAINT work_item_linked_issues_pkey PRIMARY KEY (work_item_id),
    CONSTRAINT work_item_linked_issues_issue_key UNIQUE (issue_id),
    CONSTRAINT work_item_linked_issues_identity_check CHECK (((work_item_id <> ''::text) AND (issue_id > 0) AND (issue_number > 0)))
);

CREATE TRIGGER work_item_linked_issues_immutable BEFORE DELETE OR UPDATE ON public.work_item_linked_issues FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_record_change();

CREATE TABLE public.coordinator_participants (
    work_item_id text NOT NULL,
    "position" integer NOT NULL,
    id text NOT NULL,
    profile text NOT NULL,
    session_id text NOT NULL,
    -- The platform collected the Participant's retained state, so a resume gives its Agent Profile a new Participant (phase-two V5).
    retired boolean DEFAULT false NOT NULL,
    -- The Participant no longer runs its Agent Profile: the Work Item was bound to another Workflow, or the Profile's runtime binding changed (decision 0082, phase-two V11).
    superseded boolean DEFAULT false NOT NULL,
    -- The digest of the runtime binding the Participant's first Turn submission bound it to, '' before then (phase-two V11).
    runtime_binding text DEFAULT ''::text NOT NULL,
    CONSTRAINT coordinator_participants_pkey PRIMARY KEY (work_item_id, "position"),
    CONSTRAINT coordinator_participants_id_key UNIQUE (work_item_id, id),
    CONSTRAINT coordinator_participants_session_key UNIQUE (work_item_id, session_id),
    CONSTRAINT coordinator_participants_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT coordinator_participants_position_check CHECK (("position" >= 0)),
    CONSTRAINT coordinator_participants_identity_check CHECK (((id <> ''::text) AND (profile <> ''::text) AND (session_id <> ''::text))),
    CONSTRAINT coordinator_participants_runtime_binding_check CHECK (((runtime_binding = ''::text) OR (runtime_binding ~ '^[0-9a-f]{64}$'::text)))
);

-- One current Participant per Agent Profile: neither retired nor superseded (Q22, phase-two V5 and V11).
CREATE UNIQUE INDEX coordinator_participants_profile_idx ON public.coordinator_participants USING btree (work_item_id, profile) WHERE ((NOT retired) AND (NOT superseded));

CREATE TABLE public.coordinator_attempts (
    work_item_id text NOT NULL,
    number integer NOT NULL,
    definition_hash text NOT NULL,
    source_commit text NOT NULL,
    state text NOT NULL,
    -- The Human Handoff record of an Attempt in HUMAN_HANDOFF (phase-two V3, Q12).
    handoff_cause text,
    handoff_activation_id text,
    handoff_event_id text,
    handoff_effect_id text,
    handoff_detail text,
    -- The Stage whose activation an exhausted budget refused, which a resume restarts (phase-two V5).
    handoff_stage text,
    -- The activation the handoff interrupted, and the trigger occurrence a refused budget recorded (phase-two V5 r1).
    handoff_interrupted text,
    handoff_occurrence text,
    -- The provider's opaque record of what the refused human trigger supplied to the Stage's inputs, when its
    -- budget refused it while no activation was active, which a resume of the refused Stage restarts with,
    -- stored byte for byte as the provider wrote it, NULL for none (phase-two V9 r2, Q11, Q17).
    handoff_trigger_input bytea,
    -- When the Attempt moved to Human Handoff, after which what Users write reaches the Turn that
    -- omnigrex:run resumes (phase-two V9, LL5).
    handoff_at timestamp with time zone,
    -- The Role of each agent Stage's Agent Profile at the Attempt's commit, by Stage name, which
    -- counts its Human Handoffs by Role (phase-two V13).
    stage_roles jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT coordinator_attempts_pkey PRIMARY KEY (work_item_id, number),
    CONSTRAINT coordinator_attempts_stage_roles_check CHECK ((jsonb_typeof(stage_roles) = 'object'::text)),
    CONSTRAINT coordinator_attempts_work_item_fkey FOREIGN KEY (work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT coordinator_attempts_definition_fkey FOREIGN KEY (definition_hash) REFERENCES public.coordinator_definition_snapshots(hash),
    CONSTRAINT coordinator_attempts_number_check CHECK ((number > 0)),
    CONSTRAINT coordinator_attempts_source_commit_check CHECK ((source_commit <> ''::text)),
    CONSTRAINT coordinator_attempts_state_check CHECK ((state = ANY (ARRAY['ACTIVE'::text, 'COMPLETED'::text, 'HUMAN_HANDOFF'::text, 'CANCELLED'::text]))),
    CONSTRAINT coordinator_attempts_handoff_check CHECK ((((state = 'HUMAN_HANDOFF'::text) = (handoff_cause IS NOT NULL)) AND ((handoff_cause IS NULL) = (handoff_activation_id IS NULL)) AND ((handoff_cause IS NULL) = (handoff_detail IS NULL)) AND ((handoff_cause IS NOT NULL) OR ((handoff_event_id IS NULL) AND (handoff_effect_id IS NULL))))),
    CONSTRAINT coordinator_attempts_handoff_stage_check CHECK (((handoff_stage IS NULL) OR ((handoff_stage <> ''::text) AND (handoff_cause = 'LIMIT_EXHAUSTED'::text)))),
    CONSTRAINT coordinator_attempts_handoff_occurrence_check CHECK (((handoff_occurrence IS NULL) OR (handoff_cause = 'LIMIT_EXHAUSTED'::text))),
    CONSTRAINT coordinator_attempts_handoff_trigger_input_check CHECK (((handoff_trigger_input IS NULL) OR ((handoff_occurrence IS NOT NULL) AND (handoff_interrupted IS NULL)))),
    CONSTRAINT coordinator_attempts_handoff_interrupted_check CHECK (((handoff_interrupted IS NULL) OR (handoff_cause IS NOT NULL))),
    CONSTRAINT coordinator_attempts_handoff_at_check CHECK (((handoff_at IS NULL) OR (handoff_cause IS NOT NULL))),
    CONSTRAINT coordinator_attempts_handoff_cause_check CHECK (((handoff_cause IS NULL) OR (handoff_cause = ANY (ARRAY['LIMIT_EXHAUSTED'::text, 'EFFECT_FAILED'::text, 'NO_OUTCOME'::text, 'STEP_BUDGET_EXHAUSTED'::text, 'PROMPT_FAILED'::text, 'TURN_FAILED'::text, 'MUTATIONS_UNRECONCILED'::text, 'BLOCKED'::text, 'CHECKS_TIMED_OUT'::text, 'CHANGE_PROPOSAL_CHANGED'::text, 'CHECKS_UNREADABLE'::text, 'MERGE_REFUSED'::text, 'MERGE_TIMED_OUT'::text, 'PUBLISH_REFUSED'::text, 'PUBLISH_TIMED_OUT'::text]))))
);

CREATE TABLE public.coordinator_activations (
    work_item_id text NOT NULL,
    attempt_number integer NOT NULL,
    "position" integer NOT NULL,
    id text NOT NULL,
    stage text NOT NULL,
    trigger text NOT NULL,
    state text NOT NULL,
    participant_id text,
    turn_request_id text,
    outcome text,
    outcome_head text,
    outcome_summary text,
    outcome_operation text,
    -- The declared summary without the deployment's credentials, computed when the declaration was
    -- accepted; outcome_summary keeps it as written (phase-two V8, LL3).
    outcome_summary_redacted text,
    -- The declared Stage output as written, NULL for none, and its copy without the deployment's credentials, NULL
    -- when the output held none (decision 0092).
    outcome_output text,
    outcome_output_redacted text,
    -- The plan revision number of a plan_published declaration in the Work Item, counted from 1, and the
    -- default-branch commit its Turn investigated (M6-Q6).
    plan_revision integer,
    investigated_commit text,
    -- The number of the Work Item's own plan revision that a repository_publish activation published with its decided
    -- outcome, NULL for every other activation (decision 0101, M7-Q68). The coordinator checks that it names one of
    -- the Work Item's plan revisions.
    published_revision integer,
    -- When the activation ended (M7 slice S9).
    ended_at timestamp with time zone,
    -- The tool grant and the provider's opaque evidence state, frozen before the Turn's first submission (phase-two V3, F2e-3a).
    -- The evidence state is stored byte for byte as the provider wrote it, NULL when the provider recorded none.
    capabilities text[],
    evidence_state bytea,
    -- The activation's Turn ended without an outcome and its result is being settled, so no human input is queued for it (phase-two V6, decision 0076).
    settling boolean DEFAULT false NOT NULL,
    -- The activation queue (phase-two V5, Q15): the revision the trigger carried, the human trigger occurrence that
    -- requested the activation, and why a queued activation ended without having been active.
    revision text,
    -- The Change Proposal head the activation's Turns work on, frozen with the Turn grant (phase-two V5).
    head text,
    -- The Turn request whose first submission froze head (phase-two V5 r1).
    head_request text,
    -- An activation a handoff ended while its Turn was unfinished, until its result is consumed (phase-two V5 r1).
    stopping boolean DEFAULT false NOT NULL,
    occurrence text,
    dropped text,
    -- The provider's opaque record of what the human trigger occurrence supplies to the Stage's inputs, such as
    -- the text after a command's line, stored byte for byte as the provider wrote it, NULL for none (phase-two V9, Q17).
    trigger_input bytea,
    -- The human trigger occurrence that requested the activation was made on the Work Item's Change Proposal
    -- instead of its subject, so its consumption acts there (phase-two V10, Q16).
    on_change_proposal boolean DEFAULT false NOT NULL,
    -- The evaluation state of a github_checks activation, which runs no Turn (phase-two V4, Q10): the
    -- head it evaluates, when that evaluation started, its kept deadline, its next poll, and the claim of
    -- a poll in progress, NULL when none is set; such an activation never settles. The provider's opaque evaluation state,
    -- stored byte for byte as the provider wrote it, NULL until the provider records one (F2e-3a). All are NULL for an
    -- activation of an agent Stage.
    checks_head text,
    checks_started timestamp with time zone,
    checks_deadline timestamp with time zone,
    checks_next_poll timestamp with time zone,
    checks_claimed_until timestamp with time zone,
    checks_state bytea,
    -- The evaluation is on the default branch's head that the provider reads once the activation started, so checks_head
    -- is empty until that read (M7-Q66).
    checks_provider_head boolean DEFAULT false NOT NULL,
    CONSTRAINT coordinator_activations_pkey PRIMARY KEY (work_item_id, attempt_number, "position"),
    CONSTRAINT coordinator_activations_id_key UNIQUE (work_item_id, id),
    CONSTRAINT coordinator_activations_turn_request_key UNIQUE (work_item_id, turn_request_id),
    CONSTRAINT coordinator_activations_occurrence_key UNIQUE (work_item_id, occurrence),
    CONSTRAINT coordinator_activations_attempt_fkey FOREIGN KEY (work_item_id, attempt_number) REFERENCES public.coordinator_attempts(work_item_id, number),
    CONSTRAINT coordinator_activations_participant_fkey FOREIGN KEY (work_item_id, participant_id) REFERENCES public.coordinator_participants(work_item_id, id),
    CONSTRAINT coordinator_activations_position_check CHECK (("position" >= 0)),
    CONSTRAINT coordinator_activations_identity_check CHECK (((id <> ''::text) AND (stage <> ''::text) AND (trigger <> ''::text))),
    CONSTRAINT coordinator_activations_state_check CHECK ((state = ANY (ARRAY['PENDING'::text, 'ACTIVE'::text, 'ENDED'::text]))),
    CONSTRAINT coordinator_activations_declaration_check CHECK (
        ((outcome IS NULL) AND (outcome_head IS NULL) AND (outcome_summary IS NULL) AND (outcome_summary_redacted IS NULL)
            AND (outcome_output IS NULL) AND (outcome_output_redacted IS NULL) AND (plan_revision IS NULL) AND (investigated_commit IS NULL)
            AND (outcome_operation IS NULL))
        OR ((outcome <> ''::text) AND (outcome_summary <> ''::text) AND (outcome_operation <> ''::text)
            AND ((outcome_output_redacted IS NULL) OR (outcome_output IS NOT NULL)))),
    CONSTRAINT coordinator_activations_plan_revision_check CHECK (
        ((plan_revision IS NULL) AND (investigated_commit IS NULL))
        OR ((plan_revision >= 1) AND (investigated_commit <> ''::text))),
    CONSTRAINT coordinator_activations_published_revision_check CHECK (
        (published_revision IS NULL)
        OR ((published_revision >= 1) AND (outcome IS NOT NULL) AND (checks_started IS NOT NULL) AND (plan_revision IS NULL))),
    CONSTRAINT coordinator_activations_ended_at_check CHECK ((ended_at IS NULL) OR (state = 'ENDED'::text)),
    CONSTRAINT coordinator_activations_on_change_proposal_check CHECK (((NOT on_change_proposal) OR (occurrence IS NOT NULL))),
    CONSTRAINT coordinator_activations_stopping_check CHECK (((NOT stopping) OR ((state = 'ENDED'::text) AND (capabilities IS NOT NULL)))),
    CONSTRAINT coordinator_activations_dropped_check CHECK (((dropped IS NULL) OR ((dropped = ANY (ARRAY['SUPERSEDED'::text, 'STALE_REVISION'::text])) AND (state = 'ENDED'::text) AND (capabilities IS NULL) AND (outcome IS NULL) AND (NOT settling)))),
    CONSTRAINT coordinator_activations_grant_check CHECK (((capabilities IS NOT NULL) OR ((evidence_state IS NULL) AND (head IS NULL) AND (head_request IS NULL)))),
    CONSTRAINT coordinator_activations_checks_check CHECK (
        ((checks_head IS NULL) AND (checks_started IS NULL) AND (checks_deadline IS NULL) AND (checks_next_poll IS NULL)
            AND (checks_claimed_until IS NULL) AND (checks_state IS NULL) AND (NOT checks_provider_head))
        OR (((checks_head <> ''::text) OR checks_provider_head) AND (checks_started IS NOT NULL) AND (checks_deadline IS NOT NULL)
            AND (checks_started <= checks_deadline) AND (participant_id IS NULL) AND (turn_request_id IS NULL)
            AND (capabilities IS NULL) AND (NOT settling)))
);

-- The due checks polls of active github_checks activations (phase-two V4).
CREATE INDEX coordinator_activations_checks_poll_idx ON public.coordinator_activations USING btree (checks_next_poll) WHERE ((state = 'ACTIVE'::text) AND (checks_head IS NOT NULL));

-- One active activation per Work Item (Q15).
CREATE UNIQUE INDEX coordinator_activations_one_active_idx ON public.coordinator_activations USING btree (work_item_id) WHERE (state = 'ACTIVE'::text);

CREATE UNIQUE INDEX coordinator_activations_plan_revision_idx ON public.coordinator_activations USING btree (work_item_id, plan_revision) WHERE (plan_revision IS NOT NULL);

-- Events emitted by omnigrex_event actions (phase-two V2, plan section 3.4), committed with
-- the change that emitted them; an event's activation, or why it activated none, is part of it.
CREATE TABLE public.coordinator_events (
    work_item_id text NOT NULL,
    "position" integer NOT NULL,
    id text NOT NULL,
    attempt_number integer NOT NULL,
    name text NOT NULL,
    -- NULL for an event that a Started Work Item sent (sender_work_item_id).
    source_activation_id text,
    source_stage text NOT NULL,
    revision text,
    payload jsonb,
    activation_id text,
    refusal text,
    -- The human trigger occurrence, such as its webhook delivery, whose budget refusal on_limit_exhausted routed to its
    -- handling Stage by this event, NULL for any other event (M7-Q39).
    occurrence text,
    -- An event that the Work Item sends to its Source Work Item, which activates nothing in its own Work Item and
    -- which an effect of its own delivers (decision 0098, M7-Q24, Q78).
    to_source boolean DEFAULT false NOT NULL,
    -- The Started Work Item that sent the event to this Work Item, its Source Work Item, NULL for an event of the Work
    -- Item itself: its source_stage is the sender's Stage, or empty when the sender has none, and it is refused
    -- ATTEMPT_INACTIVE when the source's latest Attempt was not active (M7-Q24, Q36).
    sender_work_item_id text,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT coordinator_events_pkey PRIMARY KEY (work_item_id, "position"),
    CONSTRAINT coordinator_events_occurrence_key UNIQUE (work_item_id, occurrence),
    CONSTRAINT coordinator_events_occurrence_check CHECK (((occurrence IS NULL) OR (occurrence <> ''::text))),
    CONSTRAINT coordinator_events_to_source_check CHECK (((NOT to_source) OR ((activation_id IS NULL) AND (refusal IS NULL) AND (occurrence IS NULL)))),
    CONSTRAINT coordinator_events_id_key UNIQUE (work_item_id, id),
    CONSTRAINT coordinator_events_attempt_fkey FOREIGN KEY (work_item_id, attempt_number) REFERENCES public.coordinator_attempts(work_item_id, number),
    CONSTRAINT coordinator_events_source_fkey FOREIGN KEY (work_item_id, source_activation_id) REFERENCES public.coordinator_activations(work_item_id, id),
    CONSTRAINT coordinator_events_activation_fkey FOREIGN KEY (work_item_id, activation_id) REFERENCES public.coordinator_activations(work_item_id, id),
    CONSTRAINT coordinator_events_position_check CHECK (("position" >= 0)),
    CONSTRAINT coordinator_events_identity_check CHECK (((id <> ''::text) AND (name <> ''::text) AND (CASE WHEN (sender_work_item_id IS NULL)
        THEN ((source_activation_id IS NOT NULL) AND (source_stage <> ''::text))
        ELSE ((sender_work_item_id <> ''::text) AND (sender_work_item_id <> work_item_id) AND (source_activation_id IS NULL)
            AND (NOT to_source) AND (revision IS NULL) AND (occurrence IS NULL)) END))),
    CONSTRAINT coordinator_events_payload_check CHECK (((payload IS NULL) OR (jsonb_typeof(payload) = 'object'::text))),
    CONSTRAINT coordinator_events_refusal_check CHECK (((refusal IS NULL) OR ((activation_id IS NULL) AND (CASE refusal
        WHEN 'BUDGET_EXHAUSTED'::text THEN true
        WHEN 'ATTEMPT_COMPLETED'::text THEN (sender_work_item_id IS NULL)
        WHEN 'ATTEMPT_INACTIVE'::text THEN (sender_work_item_id IS NOT NULL)
        ELSE false END))))
);

CREATE TRIGGER coordinator_events_immutable BEFORE DELETE OR UPDATE ON public.coordinator_events FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_record_change();

-- The waits of activations for human answers (phase-two V6, decision 0055): the Turn request
-- whose declaration began each wait, with its Agent Turn and the declaration moved from the
-- activation, and the Turn request that continued the activation with the answers delivered to
-- it, NULL while the activation still waits.
CREATE TABLE public.coordinator_waits (
    work_item_id text NOT NULL,
    "position" integer NOT NULL,
    activation_id text NOT NULL,
    turn_request_id text NOT NULL,
    agent_turn_id text NOT NULL,
    outcome text NOT NULL,
    outcome_summary text NOT NULL,
    outcome_operation text NOT NULL,
    -- The declared summary without the deployment's credentials (phase-two V8, LL3).
    outcome_summary_redacted text DEFAULT ''::text NOT NULL,
    -- The declared Stage output, '' for none, and its copy without the deployment's credentials (decision 0092).
    outcome_output text DEFAULT ''::text NOT NULL,
    outcome_output_redacted text DEFAULT ''::text NOT NULL,
    -- When the wait began (M7 slice S9).
    began_at timestamp with time zone,
    continuation_turn_request_id text,
    answers jsonb,
    closed boolean NOT NULL,
    CONSTRAINT coordinator_waits_pkey PRIMARY KEY (work_item_id, "position"),
    CONSTRAINT coordinator_waits_turn_request_key UNIQUE (work_item_id, turn_request_id),
    CONSTRAINT coordinator_waits_activation_fkey FOREIGN KEY (work_item_id, activation_id) REFERENCES public.coordinator_activations(work_item_id, id),
    CONSTRAINT coordinator_waits_position_check CHECK (("position" >= 0)),
    CONSTRAINT coordinator_waits_declaration_check CHECK (((turn_request_id <> ''::text) AND (agent_turn_id <> ''::text) AND (outcome <> ''::text) AND (outcome_summary <> ''::text) AND (outcome_operation <> ''::text))),
    CONSTRAINT coordinator_waits_continuation_check CHECK ((((continuation_turn_request_id IS NULL) AND (answers IS NULL)) OR ((continuation_turn_request_id <> ''::text) AND (jsonb_typeof(answers) = 'array'::text)))),
    CONSTRAINT coordinator_waits_closed_check CHECK (((NOT closed) OR (continuation_turn_request_id IS NULL)))
);

CREATE INDEX coordinator_waits_open_idx ON public.coordinator_waits USING btree (work_item_id) WHERE ((continuation_turn_request_id IS NULL) AND (NOT closed));

-- A wait is append-only: its declaration and its beginning never change, it is never deleted, and it changes
-- once, when its continuation starts with the answers delivered to it or when a Human Handoff
-- closes it.
CREATE FUNCTION public.reject_coordinator_wait_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.continuation_turn_request_id IS NOT NULL OR OLD.closed
        OR (NEW.work_item_id, NEW."position", NEW.activation_id, NEW.turn_request_id, NEW.agent_turn_id, NEW.outcome, NEW.outcome_summary, NEW.outcome_summary_redacted,
            NEW.outcome_output, NEW.outcome_output_redacted, NEW.outcome_operation, NEW.began_at)
            IS DISTINCT FROM (OLD.work_item_id, OLD."position", OLD.activation_id, OLD.turn_request_id, OLD.agent_turn_id, OLD.outcome, OLD.outcome_summary, OLD.outcome_summary_redacted,
            OLD.outcome_output, OLD.outcome_output_redacted, OLD.outcome_operation, OLD.began_at) THEN
        RAISE EXCEPTION 'coordinator_waits records change only once, when their continuation starts or they are closed';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER coordinator_waits_append_only BEFORE DELETE OR UPDATE ON public.coordinator_waits FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_wait_change();

-- The ordered effect queue of each Work Item (phase-two V2, Q14): durable effect jobs with
-- deterministic idempotency keys and bounded retries, written atomically with the Work Item
-- change that queued them. A FAILED effect is the durable record of exhausted retries; a SKIPPED
-- effect never ran because its Attempt moved to Human Handoff for the FAILED effect before it, or
-- because the closure of its Issue cancelled its Attempt (phase-two V7). The FAILED effect of an
-- action with ignore_failure blocks nothing (phase-two V7, Q14).
CREATE TABLE public.coordinator_effects (
    work_item_id text NOT NULL,
    "position" integer NOT NULL,
    id text NOT NULL,
    attempt_number integer NOT NULL,
    activation_id text NOT NULL,
    kind text NOT NULL,
    value text NOT NULL,
    state text NOT NULL,
    tries integer NOT NULL,
    not_before timestamp with time zone,
    claimed_until timestamp with time zone,
    last_error text,
    finished_at timestamp with time zone,
    ignore_failure boolean DEFAULT false NOT NULL,
    -- When the effect was queued, from which a due effect without a retry time is pending (phase-two V13).
    queued_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    -- The options of a Definition action, which the effect passes to its provider with the action
    -- context: what of it the action appends, and redact: false (phase-two V8, Q14, LL3).
    include_agent_output boolean DEFAULT false NOT NULL,
    include_handoff_cause boolean DEFAULT false NOT NULL,
    unredacted boolean DEFAULT false NOT NULL,
    -- The target of an action on the Work Item's Change Proposal instead of its subject (phase-two V10, plan
    -- section 3.8): the provider's opaque reference of the Change Proposal, resolved when the action was queued,
    -- or NULL when the Work Item had none, which skipped the action.
    on_change_proposal boolean DEFAULT false NOT NULL,
    change_proposal jsonb,
    -- The options of a Definition action that are its kind's own members, such as the labels of a github_issue_create
    -- action, as the action's canonical JSON object, NULL for none, never changed once queued (decision 0096).
    options text,
    -- When the effect's first try was claimed, NULL before it, which bounds what an earlier try may have done.
    first_try timestamp with time zone,
    -- The order in which the store first recorded the effect, across the Work Items: the effect worker takes the Work
    -- Items whose next effects are due at the same time in it (M7-Q20).
    recorded bigint GENERATED ALWAYS AS IDENTITY,
    CONSTRAINT coordinator_effects_pkey PRIMARY KEY (work_item_id, "position"),
    CONSTRAINT coordinator_effects_id_key UNIQUE (work_item_id, id),
    CONSTRAINT coordinator_effects_attempt_fkey FOREIGN KEY (work_item_id, attempt_number) REFERENCES public.coordinator_attempts(work_item_id, number),
    CONSTRAINT coordinator_effects_activation_fkey FOREIGN KEY (work_item_id, activation_id) REFERENCES public.coordinator_activations(work_item_id, id),
    CONSTRAINT coordinator_effects_position_check CHECK (("position" >= 0)),
    CONSTRAINT coordinator_effects_identity_check CHECK (((id <> ''::text) AND (kind <> ''::text))),
    CONSTRAINT coordinator_effects_state_check CHECK ((state = ANY (ARRAY['PENDING'::text, 'DONE'::text, 'FAILED'::text, 'SKIPPED'::text]))),
    CONSTRAINT coordinator_effects_tries_check CHECK ((tries >= 0)),
    CONSTRAINT coordinator_effects_change_proposal_check CHECK ((((change_proposal IS NULL) OR (on_change_proposal AND (jsonb_typeof(change_proposal) = 'object'::text))) AND ((NOT on_change_proposal) OR (change_proposal IS NOT NULL) OR (state = 'SKIPPED'::text)))),
    CONSTRAINT coordinator_effects_finished_check CHECK (((state = ANY (ARRAY['DONE'::text, 'FAILED'::text])) = (finished_at IS NOT NULL)))
);

CREATE INDEX coordinator_effects_pending_idx ON public.coordinator_effects USING btree (not_before) WHERE (state = 'PENDING'::text);

CREATE TRIGGER coordinator_definition_snapshots_immutable BEFORE DELETE OR UPDATE ON public.coordinator_definition_snapshots FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_record_change();

-- A Participant changes only when it retires, when it is superseded, and when it records its runtime binding, each once (phase-two V5 and V11).
CREATE FUNCTION public.reject_coordinator_participant_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' OR (OLD.retired AND NOT NEW.retired) OR (OLD.superseded AND NOT NEW.superseded)
        OR (OLD.runtime_binding <> '' AND NEW.runtime_binding IS DISTINCT FROM OLD.runtime_binding)
        OR (NEW.work_item_id, NEW."position", NEW.id, NEW.profile, NEW.session_id) IS DISTINCT FROM (OLD.work_item_id, OLD."position", OLD.id, OLD.profile, OLD.session_id) THEN
        RAISE EXCEPTION 'coordinator_participants records change only when they retire, are superseded, or record their runtime binding, each once';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER coordinator_participants_retire_only BEFORE DELETE OR UPDATE ON public.coordinator_participants FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_participant_change();

-- The links of the Work Items that a Dispatcher started through create_work_item to their Source Work Items (decision
-- 0097, M7-Q22). A link is reserved under its key, unique within its Source Work Item, before the Started Work Item's
-- Issue is created, with the Workflow it is started into, its title, the SHA-256 of its content, by which a repeated
-- call with the same key is the same Work Item (M7-Q6), and the keys it depends on, which count as content (M7-Q40).
-- reserved_at is when the key was reserved, on the coordinator's clock, and called_at when the latest call that may
-- create the Issue began, which a call again moves forward before it creates anything. work_item_id records the
-- Started Work Item once its Issue exists, whose row of work_item_linked_issues the same write records; NULL until then.
-- settled and settled_at record why and when the link stopped needing a binding by the effect worker: BOUND once its
-- Started Work Item is bound, CLOSED when its Issue was closed, or gone, when the coordinator would have bound it, which
-- it then never does (Q12), though a human's binding label can still bind it after a reopening, and RETIRED when no
-- Issue of its reserved key was found once no call of the key could still create it. linked records the linking comment
-- on the Source Work Item's Issue: POSTED, or ABANDONED after a failure that no retry cures. reported records, on a
-- CLOSED link only, that the built-in work_item.closed of its closure reached the Source Work Item (M7-Q78).
-- plan_pins are the Pinned plans, nearest source first, each a Work Item, work_item, and the number of one of its plan
-- revisions, revision (decision 0100, M7-Q34, Q42): each call again replaces them while work_item_id is NULL.
-- reservation_order numbers the links in the order their keys were reserved (M7-Q28).
-- A Work Item has at most one source (M7-Q14), a link records its Started Work Item, a final settlement, linked, and
-- reported once each, a call again or the record of the Started Work Item ends a retirement, and a link is never
-- deleted (M7-Q35, Q71).
CREATE TABLE public.coordinator_started_work_items (
    source_work_item_id text NOT NULL,
    key text NOT NULL,
    workflow text NOT NULL,
    title text NOT NULL,
    content_sha256 text NOT NULL,
    depends_on text[] DEFAULT '{}'::text[] NOT NULL,
    reserved_at timestamp with time zone NOT NULL,
    reservation_order bigint GENERATED ALWAYS AS IDENTITY,
    called_at timestamp with time zone NOT NULL,
    work_item_id text,
    settled text,
    settled_at timestamp with time zone,
    linked text,
    reported boolean DEFAULT false NOT NULL,
    plan_pins jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT coordinator_started_work_items_pkey PRIMARY KEY (source_work_item_id, key),
    CONSTRAINT coordinator_started_work_items_source_work_item_id_fkey FOREIGN KEY (source_work_item_id) REFERENCES public.coordinator_work_items(id),
    CONSTRAINT coordinator_started_work_items_work_item_key UNIQUE (work_item_id),
    CONSTRAINT coordinator_started_work_items_linked_issue_fkey FOREIGN KEY (work_item_id) REFERENCES public.work_item_linked_issues(work_item_id),
    CONSTRAINT coordinator_started_work_items_key_check CHECK (((key <> ''::text) AND (octet_length(key) <= 64))),
    CONSTRAINT coordinator_started_work_items_content_check CHECK (((workflow <> ''::text) AND (title <> ''::text)
        AND (content_sha256 ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT coordinator_started_work_items_depends_on_check CHECK (((cardinality(depends_on) <= 100)
        AND (array_position(depends_on, NULL::text) IS NULL) AND (array_position(depends_on, ''::text) IS NULL)
        AND (array_position(depends_on, key) IS NULL))),
    CONSTRAINT coordinator_started_work_items_called_check CHECK ((called_at >= reserved_at)),
    CONSTRAINT coordinator_started_work_items_started_check CHECK (((work_item_id IS NULL) OR ((work_item_id <> ''::text) AND (work_item_id <> source_work_item_id)))),
    -- A CASE expression, so no NULL column makes the check unknown, which a CHECK accepts.
    CONSTRAINT coordinator_started_work_items_settled_check CHECK ((CASE WHEN (settled IS NULL) THEN (settled_at IS NULL)
        WHEN (settled = ANY (ARRAY['BOUND'::text, 'CLOSED'::text])) THEN ((settled_at IS NOT NULL) AND (work_item_id IS NOT NULL))
        WHEN (settled = 'RETIRED'::text) THEN ((settled_at IS NOT NULL) AND (work_item_id IS NULL))
        ELSE false END)),
    CONSTRAINT coordinator_started_work_items_linked_check CHECK (((linked IS NULL)
        OR ((linked = ANY (ARRAY['POSTED'::text, 'ABANDONED'::text])) AND (work_item_id IS NOT NULL)))),
    CONSTRAINT coordinator_started_work_items_reported_check CHECK (((NOT reported) OR (settled = 'CLOSED'::text))),
    CONSTRAINT coordinator_started_work_items_plan_pins_check CHECK ((jsonb_typeof(plan_pins) = 'array'::text))
);

-- max_per_source counts a Source Work Item's links into one Workflow (M7-Q23).
CREATE INDEX coordinator_started_work_items_workflow_idx ON public.coordinator_started_work_items USING btree (source_work_item_id, workflow);

-- list_work_items lists a source's links in the order of their reservations (M7-Q28).
CREATE UNIQUE INDEX coordinator_started_work_items_order_idx ON public.coordinator_started_work_items USING btree (source_work_item_id, reservation_order);

-- The effect worker reads the links it has yet to finish, oldest reservation first.
CREATE INDEX coordinator_started_work_items_unfinished_idx ON public.coordinator_started_work_items USING btree (reserved_at, source_work_item_id, key)
    WHERE ((settled IS NULL) OR ((settled = 'CLOSED'::text) AND (NOT reported)) OR ((work_item_id IS NOT NULL) AND (linked IS NULL)));

CREATE FUNCTION public.reject_coordinator_started_work_item_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE'
        OR (NEW.source_work_item_id, NEW.key, NEW.workflow, NEW.title, NEW.content_sha256, NEW.reserved_at, NEW.depends_on, NEW.reservation_order)
            IS DISTINCT FROM (OLD.source_work_item_id, OLD.key, OLD.workflow, OLD.title, OLD.content_sha256, OLD.reserved_at, OLD.depends_on, OLD.reservation_order)
        OR (OLD.work_item_id IS NOT NULL AND (NEW.work_item_id, NEW.plan_pins) IS DISTINCT FROM (OLD.work_item_id, OLD.plan_pins))
        OR NEW.called_at < OLD.called_at
        OR (OLD.work_item_id IS NOT NULL AND NEW.called_at <> OLD.called_at)
        OR (OLD.linked IS NOT NULL AND NEW.linked IS DISTINCT FROM OLD.linked)
        OR (OLD.reported AND NOT NEW.reported)
        OR (OLD.settled IS NOT NULL AND (NEW.settled, NEW.settled_at) IS DISTINCT FROM (OLD.settled, OLD.settled_at)
            AND NOT (OLD.settled = 'RETIRED' AND NEW.settled IS NULL AND OLD.work_item_id IS NULL)) THEN
        RAISE EXCEPTION 'coordinator_started_work_items records change only when they are called again, record their Started Work Item, its linking comment, or its report, or settle once; their plan pins change only before they record their Started Work Item';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER coordinator_started_work_items_append_only BEFORE DELETE OR UPDATE ON public.coordinator_started_work_items
    FOR EACH ROW EXECUTE FUNCTION public.reject_coordinator_started_work_item_change();
