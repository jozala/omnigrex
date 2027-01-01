# Configure logs, traces, and application metrics

[Operator guide](README.md) · [Troubleshooting](troubleshooting.md)

Logs are JSON on stdout, so the Docker log collection of your host picks them up.
Preserve JSON fields and keep domain IDs, trace/span IDs, diagnostic call IDs, and GitHub request IDs out of log stream labels.
There is no direct OpenTelemetry log export or public metrics endpoint.

## Turn startup durations

`startup step finished` INFO records expose startup phases with `component`, `step`, `duration_seconds`, and `outcome` (`success`, `failure`, `cancelled`, or `timeout`).
Filter by `agent_turn_id` to see submission and launch together; execution-side records also carry `execution_epoch`.
Control-plane phase records include `started_at`, measured before the work, while their log timestamp is when the component returns and emits its timing records.
A submission that fails before acceptance has no Turn ID: find it by `turn_request_id` instead.
No extra provider or Git calls are made to collect these timings.

| Component | Timed work |
| --- | --- |
| `coordinator_submit` | Provider read setup, activation lookup, Agent Profile reads, Participant binding, Turn intent, frozen grant, Turn inputs, collaboration, Session provisioning, request encoding, and submission. |
| `launcher` | Fence validation, launch intent, Runtime Profile binding, workspace, Turn configuration and paths, lease refresh, MCP registration, Runtime State, process compilation, repository credential refresh, execution engine, process creation/start, input materialization, and Session preparation. |
| `workspace` | Storage-writer admission and preparation under that admission. |
| `workspace_prepare` | Directories, clone, local Git configuration, fetch, checkout/reset/clean, promotion, and retired-workspace removal. |
| `microsandbox_create` | Image validation, creation lock, durable reservation, diagnostic microVM including cleanup when needed, sandbox definition, dispatch admission, native sandbox creation, ledger binding, sandbox inspection, guest preparation, and final journal persistence. |
| `microsandbox_guest` | Guest ownership, launch file and PID setup, then private dockerd readiness when requested. |
| `repository_environment` | Environment admission, tool deletion, scratch setup, configuration inspection, `mise install`, `mise env`, activation validation, optional tool diagnostics, and scratch removal. |

For JSON orchestrator logs collected into a file:

```sh
jq 'select(.msg == "startup step finished" and .agent_turn_id == "TURN-ID") | {agent_turn_id, execution_epoch, component, step, started_at, duration_seconds, outcome, install_ran}' orchestrator.jsonl
```

In Loki, filter parsed fields on the orchestrator stream, for example `{service_name="omnigrex"} | json | agent_turn_id="TURN-ID" | msg="startup step finished"`.
Keep IDs as parsed fields, never stream or metric labels.
Phases partition the work of their own component; child components overlap their parent phases, so do not sum all components together.
Skipped optional work has no timing record, except inexpensive conditional checks included in the containing phase.
Timings are emitted when each component returns, including on error; a process killed before return or a still-hung component has no completed phase batch.
The active phase receives the failure classification, and later phases are absent.

Repository-environment records are also JSON on guest stderr, next to `repository environment ready install_ran=...`.
Production launches forward only validated timing and tool-diagnostic fields from stderr lines of at most 1024 bytes and attach the real Turn ID and execution epoch; arbitrary guest text and all mise diagnostic output stay discarded.
A Runtime Process can forward at most nine timing records; timing forwarding stops earlier at `remove_scratch` or the first failed, cancelled, or timed-out phase.
It can also forward at most one Go and one Node record, independently of timing delivery.
On successful bootstrap, `install_ran=false` means no repository tool configuration was found, so both mise commands were skipped.
`install_ran=true` with a successful `mise_install` means the installation command completed, not that it necessarily changed any tool or how many it changed.
A failed command has its own outcome, without command output or error prose.
Guest records can be absent if the Runtime Process dies before emitting them or the backend's bounded diagnostic queue drops them; absence is not zero duration or success.
These phase records do not add application metric series; existing parent operation metrics and Pi startup-readiness logs remain available.

After successful setup and scratch cleanup, `repository tool active` INFO records describe the Go and Node executables selected by the activated PATH, with `tool`, `version`, and `source`.
`source=image` means the resolved executable matches the image's bootstrap PATH or is inside the image's shared mise installation folder, `/usr/local/share/mise/installs`, including `<tool>/<version>/bin` layouts not on the bootstrap PATH.
`source=turn_install` means it is inside the newly replaced per-Turn mise installation directory after a successful install command.
Classification uses the resolved executable and directory-component boundaries, not the location of a symlink or a matching string prefix.
Links escaping either installation folder have `source=unknown` unless their resolved target independently qualifies as an image or Turn installation.
Other locations or unresolved executables have `source=unknown`; this does not infer a tool's source merely because `mise install` ran.
Version probes retain only short numeric release identifiers (also Go beta/rc identifiers), never command output, paths, or repository text.
Missing tools, failed probes, and unsupported version formats produce `version=unknown` without failing bootstrap; source and version can be unknown independently.
The two probes share a one-second deadline, do not retry, receive no runtime credentials or loader settings, and run outside the checkout with Go auto-download and persistent Go environment settings disabled.
These records describe the selected executable, not later Go toolchain switching, and remain bounded guest diagnostic claims rather than authenticated installation evidence.
Historical Pi bundles without this bootstrap instrumentation do not emit these records; they require a newly built and qualified bundle, not a development-image change.

```sh
jq 'select(.msg == "repository tool active" and .agent_turn_id == "TURN-ID") | {agent_turn_id, execution_epoch, tool, version, source}' orchestrator.jsonl
```

## Provider and subscription request failures

`Agent Session observation` records with `kind=provider_request_failed` describe an observed failed model request, including native compaction and branch-summary requests; `kind=prompt_settled` records why the Agent Turn ended.
These WARN records go to the orchestrator's stdout and survive Runtime Process cleanup.
Join them by `workflow_id`, `agent_participant_id`, `agent_session_id`, `agent_turn_id`, `execution_epoch`, and trace/span fields when available.
`retry_of_turn_id` links a retried Turn to the earlier failed or interrupted Turn.
The `runtime` field is a JSON object, with `selected_model` (the configured provider/model) and `provider_failure`:

| Field | Meaning |
| --- | --- |
| `attempt` | Locally generated UUID for one model request, not a provider ID; absent when unavailable. |
| `category` | Orchestrator-validated observed subscription category (`subscription_quota`, `subscription_auth`, `subscription_configuration`, or `subscription_temporary`); absent when unavailable. Diagnostic evidence, not a retry-policy decision. |
| `auth_mode` | `subscription` for the observed orchestrator-managed path, otherwise `unknown`. |
| `stage` | `credential`, `payload`, `provider_http`, `provider_stream`, `transport`, `local`, or `unknown`. |
| `cause` | `http`, `stream_error`, `network`, `timeout`, `cancelled`, `validation`, `protocol`, or `unknown`. |
| `http_status` | Observed status or null. At `credential` this is the **orchestrator auth endpoint**, not OpenAI. At `provider_stream`, 200 describes the initial successful response, not successful inference. |
| `code` | Explicitly allowlisted structured provider code, or `unknown`; arbitrary codes/types are discarded. |
| `retryability` | `yes`, `no`, or `unknown`; currently unknown unless explicitly observed. The broad failure category does not establish retryability. |
| `elapsed_ms` | Bounded time from request start to terminal observation, including credential resolution; null if unavailable. |
| `request_id_hash` | SHA-256 fingerprint of a bounded `x-request-id`, absent when unavailable or invalid; never the raw header. |

`subscription_temporary` is a fallback classification, **not proof of a provider outage or an OpenAI error response**.
For example, `stage=transport, cause=network, http_status=null` establishes no HTTP response; `stage=provider_http, http_status=502, code=unknown` does establish a provider HTTP error despite an unknown code.
`stage=provider_stream, http_status=200, cause=stream_error` identifies a later structured SSE error; a stream read failure can instead carry `network`, `timeout`, or `unknown`.
`payload/validation` is local request preparation, while `provider_stream/protocol` can indicate an unexpected non-SSE response.
A genuinely unobserved local/SDK cause remains unknown rather than being inferred from error prose.
Native summary requests emit their own bounded request observation even though they do not produce conversational assistant messages.
A generic `Omnigrex compaction_failed` lifecycle marker is not the only evidence: search the same Turn for `provider_request_failed` and its attempt UUID.
For native summary failures, `runtime.provider_failure.category` survives into the Turn's technical result diagnostic, while the lifecycle failure class remains `provider_failure`.
For example, a failed summary can report `provider_failure: model request failed (category=subscription_temporary stage=provider_http cause=http http_status=502 ...)`, not a runtime admission rejection.
Observed quota/auth/configuration categories on summary requests do not by themselves reroute settlement into a prerequisite failure or change retries.
An admitted aborted outcome with observed `cause=timeout` retains that cause in the Turn's technical result diagnostic; its interrupted status is unchanged.
Other providers currently retain unknown observations through the shared boundary; do not infer subscription evidence for them.

For JSON orchestrator logs collected into a file:

```sh
jq 'select(.agent_turn_id == "TURN-ID" and (.kind == "provider_request_failed" or .kind == "prompt_settled")) | {agent_turn_id, execution_epoch, failure_class, runtime, trace_id}' orchestrator.jsonl
```

In Grafana/Loki, select the orchestrator stream and filter parsed fields, for example `{service_name="omnigrex"} | json | agent_turn_id="TURN-ID"` (adapt the stream label to your collector).
Do not make Turn IDs, attempt UUIDs, fingerprints, or other correlation values stream/metric labels.
Recovery-owned interruptions may have no provider request observation, so follow their Turn and recovery logs instead of expecting a provider ID.
A Turn that fails for an infrastructure cause is retried in the same Stage activation up to `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` times, 1 by default and at most 10, before its Work Item moves to Human Handoff with cause `TURN_FAILED`; a retry uses no Stage activation budget.
Each retry logs the [coordinator warning](../reference/log-events.md#retried-turns) that names the retried Turn request, and its new Turn request records the one it retries, so the retried Turn's admitted mutations stay one operation lineage.
A retry receives again all the human input that the Turns it retries received, such as the answers that continued a wait or a steering message.
Set the limit to 0 to hand off at the first infrastructure failure; prompt failures, subscription quota, authentication, and configuration failures, prerequisite conflicts, and exhausted step budgets are never retried.
Use the [authentication recovery procedure](provider-authentication.md#recover-access) for credential problems.

Raw response bodies, arbitrary exception text/stacks, prompts, completions, tool payloads, credentials, cookie/authorization headers, and URLs/query strings are never part of this schema.
Do not enable unrestricted SDK/HTTP debug logging or reproduce a paid request merely to obtain basic failure evidence.
The original request ID cannot be recovered from its fingerprint; separately obtained evidence can be hashed for comparison.

## Microsandbox SDK failures

`Microsandbox SDK call failed` records the failing `sdk_operation`, `sdk_error_kind`, original `error`, and `duration_ms`.
Available resource name/ID/status and `agent_participant_id`, `agent_session_id`, `agent_turn_id`, and `execution_epoch` identify the execution; trace/span fields follow the calling context.
Unexpected SDK failures are ERROR; cancellation/deadline failures are WARN.
Successful calls and expected absent-sandbox lookups do not produce these records.
Native handle close/detach timeouts report an unresolved operation, not proof of completion.
The timeout record has `sdk_failure_phase=release_wait`; if native work later returns a concrete SDK error, that original cause is logged separately without repeating close/detach or extending the wait.
Failed-exec and stdin-error events are logged even when the SDK receive call returns no Go error, with `sdk_failure_event` and available path/errno details.

SDK error text is intentionally **not redacted** and can contain sensitive data, guest output, or configuration.
Restrict access to these operator logs and inspect them before sharing.
These JSON records reach Loki/Grafana through the Docker log collector, not an exporter.
Complete [native runtime log files](microsandbox-logs.md) remain host-local and are not forwarded to Grafana.

## Tracing

Tracing uses OTLP/HTTP with protobuf encoding and is inactive unless a generic or trace-specific endpoint is configured.
Both Compose stacks pass tracing settings from private deployment configuration.
For example:

```dotenv
OTEL_EXPORTER_OTLP_ENDPOINT=http://collector.example:4318
OTEL_SERVICE_NAME=omnigrex
```

The generic endpoint appends `/v1/traces`; `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is a complete URL and takes precedence.
Use the collector's HTTP endpoint, not its gRPC endpoint.
`OTEL_EXPORTER_OTLP_PROTOCOL` is unnecessary and does not select another exporter.
If authentication is needed, use URL-encoded `key=value` pairs in `OTEL_EXPORTER_OTLP_HEADERS`; `OTEL_EXPORTER_OTLP_TRACES_HEADERS` overrides them for traces.
Treat authentication headers as [private credentials](secrets.md).
Recreate the orchestrator after changing environment settings.

The collector must listen on a reachable interface and connect its receiver to an export pipeline.
Container loopback refers to the container, not the Docker host.
Docker Desktop supplies `host.docker.internal`; Linux needs a host-gateway mapping in an override or another reachable host IP.

Service identity defaults to `omnigrex` and includes the build version.
Published builds identify their commit; unversioned local builds use `dev`.
Override identity through `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES`.
The default sampler is `parentbased_always_on`.
Use `always_on` to sample all traces, or `parentbased_traceidratio` with `OTEL_TRACES_SAMPLER_ARG=0.1` for 10% of new roots while respecting parents.

### Correlate operations

Instrumentation covers HTTP requests to the webhook, MCP, and UI listeners and outbound GitHub calls with W3C trace-context and baggage propagation.
Health/readiness HTTP requests and Docker readiness/image-availability probes suppress tracing; operational Docker requests retain it.
Request bodies, tool arguments, and prompts are not trace attributes.
Traces of the UI listener hold neither the address nor any header of a request, so they name no person, and they start on their own instead of continuing a trace of the proxy.
The event stream of the UI, `GET /api/events`, has neither traces nor HTTP metrics, because it lasts as long as a page is open.

Claimed execution, webhook processing, mutation recovery, cleanup, and admitted MCP tools use fixed operation names.
Launch normally nests under execution, and clients inherit the calling context.
Admitted MCP mutations can outlive HTTP disconnection, and a tool error can occur despite HTTP 200.
Expected blocked outcomes differ from infrastructure failures.

Durable workers start independent traces; context is not persisted through queues or propagated across the Runtime Process MCP boundary.
Join investigations through `workflow_id`, `agent_participant_id`, `agent_session_id`, and `agent_turn_id` fields.
Context-aware JSON logs include `trace_id` and `span_id`, even for unsampled contexts.
A trace link may have no stored trace because of sampling or delivery loss.
Long execution spans export on completion; start logs and shorter child spans provide earlier visibility.

## Application metrics

Application metrics are independently opt-in and use OTLP/HTTP protobuf.
Both Compose stacks accept the same metrics settings.

| Configuration | Traces | Metrics |
| --- | --- | --- |
| No endpoints | Disabled | Disabled |
| Generic endpoint only | Enabled | Disabled |
| Trace endpoint only | Enabled | Disabled |
| Metrics endpoint only | Disabled | Enabled |
| Generic endpoint plus `OTEL_METRICS_EXPORTER=otlp` | Enabled | Enabled |
| Trace and metrics endpoints | Enabled | Enabled |
| `OTEL_METRICS_EXPORTER=none` | Existing endpoint-based behavior | Disabled |
| `OTEL_SDK_DISABLED=true` | Disabled | Disabled |

`otlp` requires a generic or metrics endpoint; unsupported exporter selections fail startup.
The generic endpoint appends `/v1/metrics`, while `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` is a complete URL and takes precedence.
`OTEL_EXPORTER_OTLP_METRICS_HEADERS` overrides generic headers using the same URL-encoded format.
Use HTTP(S) and header authentication rather than URL credentials.

`OTEL_METRIC_EXPORT_INTERVAL` defaults to 60000 milliseconds and `OTEL_METRIC_EXPORT_TIMEOUT` to 30000.
Compose sets `OTEL_EXPORTER_OTLP_METRICS_TIMEOUT=10000` milliseconds.
Timing values must be positive integers.
A longer interval reduces samples rather than series cardinality.

Traces and metrics share build/resource identity.
SDK views exclude unplanned library metrics and non-allowlisted application dimensions.
Durable gauges use one read-only snapshot with a five-second deadline, including connection acquisition, and a four-second statement timeout.
Observation failure omits all durable gauges and increments `omnigrex.observation.failures`; it never emits substitute zeros or cached state.
Treat missing observations as unavailable, not an empty backlog.

## Shutdown and delivery

Completed spans are batched and flushed after services stop.
Trace and metrics shutdown share a fresh `OMNIGREX_SHUTDOWN_TIMEOUT` budget; observation registration and database remain open until export finishes.
Compose defaults to a one-minute stop grace via `OMNIGREX_STOP_GRACE_PERIOD`.
Keep it longer than service draining and Turn cleanup plus a separate telemetry shutdown allowance.
Increase it when those budgets grow.
Exporter failures report safe categories without stopping Workflow processing.

### Telemetry SDK diagnostics

`telemetry SDK failure` WARN records use the orchestrator's local JSON stdout, not telemetry export.
They remain available when the collector is unreachable; no debug payload logging is required.

| Field | Meaning |
| --- | --- |
| `signal` | `metrics`, `traces`, or explicitly `unknown`. |
| `stage` | `collection` at the durable-state observation callback, `export` at the signal-specific exporter boundary, `response` for a typed partial-success response, `shutdown` at provider shutdown, or `unknown` for remaining SDK reports. |
| `error_kind` | `eof`, `unexpected_eof`, `connection_reset`, `connection_refused`, `timeout`, `cancelled`, `partial_success`, or `unknown`, derived from typed evidence rather than error prose. |
| `rejected_items` | Nonnegative integer from the pinned SDK's typed partial-success response; absent otherwise. |

For example, `signal=metrics, stage=export, error_kind=eof` establishes a metrics export that ended in EOF, not the reason the peer disconnected.
It does not establish an idle-timeout race or change exporter retries.
`error_kind=partial_success, stage=response` describes an HTTP success response with partial rejection or a server warning, not a failed request; `rejected_items` can be zero when only a warning was returned.
The exporters return such a response to the SDK as an export error, but the collector accepted the items it did not reject.
The arbitrary server message is discarded.
A failed observation of the durable state omits its gauges and increments the failure counter.

The pinned Go HTTP exporters do not expose typed HTTP rejection status to this boundary.
Such failures retain their known signal and `stage=export`, but `error_kind=unknown`; no `http_status` is emitted or inferred from the SDK's secret-bearing formatted error.
Malformed successful responses also remain unknown unless a typed underlying cause survives.
Each failed export is logged once, at the exporter boundary; the SDK's repeat of the same error through its global handler, or from the metric provider's shutdown flush, adds no second record.
Other SDK collection callbacks may fail before export without retaining signal/stage context; their global record explicitly remains unknown, never an assumed delivery failure.
A periodic metric collection that starts as provider shutdown stops the reader adds no record; the shutdown flush that follows still reports a real failure.
An export or durable-state observation already running when shutdown begins can still log `error_kind=cancelled` at its own stage even when the shutdown flush succeeds.
Partial-success extraction is pinned to the exact SDK types and safely degrades to unknown if their shape changes.

A `stage=shutdown` record is a failure of provider shutdown itself, not of the export a shutdown flush attempted.
A partial-success or failed final metric export still makes telemetry shutdown end with the orchestrator's `shut down telemetry` error.
The records are not a reliable loss counter; do not correlate unknown reports to a signal solely by timing.
No URLs, headers, raw errors/stacks, response bodies, or telemetry content are included.
Keep these fields out of metric/stream labels and use parsed JSON log queries instead.

To investigate, select the orchestrator log stream and filter `msg="telemetry SDK failure"`, then examine `signal`, `stage`, and `error_kind`.
Check collector reachability and independently available collector diagnostics for unknown exports; do not enable unrestricted HTTP/SDK logging to recover status or remote text.
After correcting the underlying configuration or collector problem, verify subsequent samples/spans arrive in the backend, since absence of warnings alone does not prove delivery.
These records do not stop Workflows, change Agent Turn outcomes, or automatically recover missing samples.

## Dashboards and alerts

Use the [application observability contract](../observability/application.md) for instrument names, queue eligibility, semantics, series budget, and dashboard and alert requirements.
Omnigrex exports `omnigrex.coordinator.attempts`, the latest Attempt of each Work Item by state, and `omnigrex.coordinator.handoffs`, its Human Handoffs by cause and Role.
Watch the `HUMAN_HANDOFF` Attempts and the Human Handoff rate for work that waits for a human; the warning `a Work Item moved to Human Handoff; no Stage runs until a human resumes it` names the Work Item, which no metric attribute does.
The `coordinator_results` and `coordinator_effects` pending categories show the coordinator's backlog of Turn results and effects.
Its application series target is bounded; inspect actual backend translation and metadata before accepting a deployment.
Configure log/trace navigation, no-data behavior, thresholds, and notifications in the deployment's own records.
Application instrumentation tests do not establish successful live collector delivery or alert behavior.

## Diagnose an Agent Turn step budget

Use the correlated per-Turn observations and settlement outcome described in the [step-budget contract](../reference/agent-step-budgets.md#per-turn-diagnostics).
Summary-only entry is pressure, not a failure verdict.
Use the [step-budget instruments](../reference/agent-metrics.md#agent-turn-step-budget-metrics) to compare effective ceilings, complete usage distributions, and summary pressure.
Keep partial/unknown usage separate and distinguish infrastructure endings from ordinary early completion.
Delivery is best-effort live telemetry, not a ledger of usage.

## Prompt, tool, and mounted-storage observations

Use the [extended application contract](../reference/agent-metrics.md#prompt-tool-and-storage-observations) for prompt-call boundaries, safe provenance, fixed tool layers, units, storage distributions, and the 2150-series target.
`caller_return` prompt samples do not confirm that guest execution stopped; `agent_turn.execute` still includes launch and finalization.
Search correlated execution/launch completion logs for original Profile source identity, exact Runtime Profile/image, and configured versus effective model fields; do not promote these to stream/metric labels.

Mounted-tree samples run at the cadence of the background cache monitor, including idle retained Participants, using configured orchestrator-visible workspace, runtime-state and mise roots on both supported backends.
No environment is created and no permission repair or cleanup is performed for collection.
An inaccessible/unsafe root is unavailable; correct deployment mounts/ownership through the normal operator procedure rather than making the monitor chmod paths.
Discovery continues across other healthy backing roots, and incomplete discovery does not prune undiscovered Participants' retained scan or warning state.
Observe `storage.observations` by bounded status and treat absent exports as unknown, not zero usage/free space.
Allocation and backing-filesystem histograms describe samples, not current totals, quotas, or exact snapshots; never sum shared capacity across Participants or repeated polls.
There is no per-owner freshness/completeness ledger, and filesystem calls cannot be preempted despite scan deadlines.
Tool-cache warnings have a threshold of their own, and these samples trigger no eviction.
Temporary `/tmp` and `/run/pi-agent` observations require the runtime companion; VM-root `/var/tmp`, host captures/native archives, and whole-host monitoring are excluded.

After deployment configuration changes, use authorized backend inspection to confirm expected sample arrival and no-data handling; absence of telemetry warnings does not prove delivery.
Client/native and server MCP counts have different boundaries and should not be merged as one population.

The [live runtime producer contract](../reference/agent-metrics.md#live-runtime-producers) supplies best-effort terminal native/client tool samples and periodic temporary-filesystem statistics.
Retained Participants keep their exact images: absent native duration or temporary samples mean unavailable coverage, not zero usage.
Tool failure flags do not identify cancellation or validation causes, and client/native duration excludes preflight, post-hooks and delivery.
Keep these populations separate from admitted MCP server work, which may outlive client waiting.
Temporary filesystem samples use metadata only and are distributions, not retained current gauges; do not sum repeated capacity/usage samples or infer current free space after process exit.
Observe no-data with allowance for the approximately 60-second sampling and export cadences; never launch an inactive Participant or rebind an image just for telemetry.

Optional filesystem delivery is also best-effort at the downstream sink boundary: rejection cannot fail the Turn, and a stalled callback does not delay settlement, cancellation or cleanup.
At most one filesystem delivery is outstanding per connection; further samples are dropped until it returns, including across later Turns if a sink ignores its cancelled context.
This holds only for filesystem samples, and not for critical or budget events.

## Set up a backend

Do the following in your observability backend, and keep its configuration outside this repository.

1. Preserve stdout JSON fields through the Docker log collection path of the host.
   Configure log-to-trace linking using `trace_id` and trace-to-log lookup scoped to the orchestrator and exact trace ID.
   Confirm no second log-ingestion route and no high-cardinality stream labels.
2. Discover actual exported names, units, resource labels, histogram translation, and metadata.
   Create one application health dashboard with active turns, Attempts by state, Human Handoffs by cause and Role, queue count/age, unresolved mutation count/age, operation outcome rates/increases, duration distributions, and domain-ID log/trace links.
   Keep infrastructure panels in the infrastructure dashboards.
3. Configure three alerts with deployment-specific thresholds and sustained observation windows.
   Alert on eligible pending age beyond the category's waiting threshold, unresolved mutations beyond the recovery window adjusted for the conservative age definition, and repeated launch/cleanup/reconciliation failures.
   Unrelated operation successes must not suppress queue alerts.
   Include `failure` and relevant `timeout` outcomes, not ordinary `domain_outcome` or one expected retry.
4. Treat missing durable gauges as unavailable observations, never zero backlog or successful recovery.
   A positive increase in `omnigrex.observation.failures` distinguishes exported database-observation failures from total application/export/collector outage.
   Use continuously emitted expected gauges and existing infrastructure health signals to detect total absence after an interval allowing collection and ingestion delay.
   Configure explicit unknown/no-data handling for each application alert; never silently resolve an alert because collection stopped.
   Set notification destinations only with deployment authorization.
5. Run one operator-approved real Agent Turn plus a failure/retry example.
   Confirm build/resource identity, parent relationships, detached mutation lifetime, domain-ID searches across independent traces, bidirectional navigation, dashboard values, and alert behavior.
   Verify idle and busy ingestion, actual added series, and the churn of an update, allowing for reporting delay rather than using month-to-date cost as an immediate signal.

Record dashboard and alert identifiers, thresholds and their rationale, observed series/ingestion, tested workloads, and any remaining live verification in the deployment's own records.
