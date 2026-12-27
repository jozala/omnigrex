# Application observability

## Application Contract

Use the [operator observability guide](../operators/observability.md#application-metrics) for configuration and lifecycle behavior.
The application uses OpenTelemetry and OTLP/HTTP; backend-specific configuration belongs outside this repository.
Logs remain JSON on stdout and use the Docker log collection route of the host.

Operation instrumentation scope is `github.com/jozala/omnigrex/operations`.
Fixed operation names are `agent_turn.execute`, `runtime_process.launch`, `mcp.tool.execute`, `webhook.process`, `mutation.recover`, `runtime_process.cleanup`, `coordinator.submit_turn`, `coordinator.consume_result`, and `coordinator.process_effect`.
Other operation names export nothing.
Only claimed/admitted work creates these spans; idle claims, readiness checks, heartbeats, and individual Agent Events do not.

The coordinator reports its operations through a neutral telemetry port of its core, which imports no telemetry provider.
`coordinator.process_effect` is one run of one claimed effect, whichever worker runs it, the drain after a binding or a consumed result included; a failed try ends with its error, so every try of a retried effect counts.
`coordinator.submit_turn` is one run of a Turn submission, nested in the `coordinator.process_effect` of its `submit_turn` effect; a submission refused because the Session is still busy is a failure that the effect retries.
`coordinator.consume_result` is one consumption of one claimed Turn result, up to its acknowledgement; a consumption whose write fails, so that the result is released for a retry, ends with its error.
An idle poll that claims no result and finds no due effect starts no operation.
Coordinator operations carry no Workflow, Stage, repository, Issue, or Work Item attribute; use the coordinator's logs, which name the Work Item, for those.

Operation-start and completion logs expose available domain IDs, Role, and Stage without fetching extra state for telemetry.
Context-aware diagnostics and operation logs include `trace_id` and `span_id` only for valid contexts, including unsampled contexts.
Normal `slog.WithGroup` behavior applies to appended correlation fields; the production logger uses no group around these fields.
Do not put trace/span IDs or domain IDs into log stream labels.

Execution finalization retains execution trace identity while keeping its independent lease-cancellation semantics.
Admitted MCP mutation spans outlive HTTP disconnection and end after actual execution and durable finalization.
Execution, runtime-originated MCP requests, and later recovery can belong to separate traces; join investigations using domain IDs.
Sampling or delivery loss can leave a log's trace link without a stored trace.
Long execution spans are exported only when they end.
[Log events](../reference/log-events.md) lists what the coordinator logs about a Work Item, and how to find `W-12` in the log.

## Metrics

These are OpenTelemetry instrument names, before backend translation.
Only the listed attributes are exported; resource metadata is additional.
Each instrument exports its declared unit, such as `s` or `{attempt}`, which backend translation may turn into a name suffix.

| Instrument | Kind / unit | Attributes | Semantics |
| --- | --- | --- | --- |
| `omnigrex.agent_turn.active` | Observable gauge / turns | None | Turns in `STARTING`, `RUNNING`, `CANCELLING`, `SETTLING`, or `RECONCILING`; excludes queued and terminal turns. |
| `omnigrex.work.pending` | Observable gauge / items | `queue_category` | Due, durably unleased, domain-eligible work in the table below. |
| `omnigrex.work.oldest_pending_age` | Observable gauge / seconds | `queue_category` | Time since the oldest eligible item's availability; zero when empty. |
| `omnigrex.mutation.unresolved` | Observable gauge / mutations | None | Mutation rows in `UNKNOWN` or `RECONCILING`, including retained history of finished owners until actually resolved. |
| `omnigrex.mutation.oldest_unresolved_age` | Observable gauge / seconds | None | Conservative upper bound from mutation `started_at`, falling back to `admitted_at`; zero when empty. |
| `omnigrex.operation.attempts` | Counter / attempts | `operation`, `outcome` | Completed observed logical attempts, independent of trace sampling. |
| `omnigrex.operation.duration` | Histogram / seconds | `operation` | Wall-clock duration including internal retry waits and finalization. |
| `omnigrex.observation.failures` | Counter / collections | None | One increment per failed durable snapshot or collection-gate timeout. |
| `omnigrex.coordinator.attempts` | Observable gauge / attempts | `state` | The latest Attempt of each Work Item by its state: `ACTIVE`, `COMPLETED`, `HUMAN_HANDOFF`, or `CANCELLED`; closed Work Items count, earlier Attempts and Work Items without an Attempt do not. |
| `omnigrex.coordinator.handoffs` | Counter / handoffs | `cause`, `role` | Human Handoffs the coordinator recorded, counted once each after the write that recorded it is durable. |

The Human Handoff `cause` is one of the causes the coordinator records on the Attempt, listed in the [application contract](#application-contract); the step budget is `STEP_BUDGET_EXHAUSTED`.
The `role` is the Role bound to the Handoff's Stage: the Stage whose activation budget a `LIMIT_EXHAUSTED` Handoff names, and otherwise the Stage of the activation the Handoff names.
An Attempt records the Role of each agent Stage's Agent Profile at its commit when it starts, so counting a Handoff reads nothing from GitHub.
The value is `DEVELOPER`, `REVIEWER`, `PLANNER`, or `DISPATCHER`, `none` for a Stage that runs no Turn, such as a `github_checks` Stage, and `unknown` for any other Role.
A duplicate delivery of a Turn result never counts a Handoff again, a write that failed counts nothing until its retry, and a write whose commit outcome is unknown may lose its count but never counts it twice.
Workflow and Stage names, repositories, Issues, and Work Items are never metric attributes; the Human Handoff warning log names the Work Item and its activation.

The unresolved-mutation age is not a precise first-UNKNOWN age: the schema does not persist that transition timestamp.
It includes execution time before ambiguity and does not reset when reconciliation changes `updated_at`.
Normal `RESERVED`/`IN_FLIGHT` work is not recovery backlog; its later transition to `UNKNOWN`/`RECONCILING` makes it eligible.
An unresolved mutation remains visible until recovery actually resolves it.

Active turns describe durable lifecycle, not live containers or occupied execution slots.

Counters reset on restart, may miss abrupt process death, and are not exactly-once durable completion counts.
One logical operation records one attempt and one duration; cleanup's bounded internal retries share that operation and expose `retry_count` on the span.
Later claimed retries count separately.
Nested operation durations overlap and must not be summed into total execution time.
Outcome values are `success`, `domain_outcome`, `failure`, `cancelled`, and `timeout`.
Expected domain results, such as an ignored webhook delivery or a Turn's own reported outcome, are domain outcomes; infrastructure errors remain failures even if their retry was acknowledged successfully.

### Queue Categories

Omnigrex observes the following explicit allowlist, not every internal job kind.
Participant retention and collection jobs are outside these pending gauges; use their own logs to investigate them.

| Category | Source and eligibility | Age origin | Threshold guidance |
| --- | --- | --- | --- |
| `execution` | Due `AVAILABLE` execution jobs with remaining attempts, a retained Participant, an automation-controlled `ACTIVE` or `CREATING` Session, and a matching queued/starting unowned Turn and control revision. | `available_at` | Configured concurrency, turn timeout, and representative queue length; capacity does not remove pending work. |
| `runtime_cleanup` | Due `AVAILABLE` registered stop jobs for the matching inactive interrupted/reconciling Turn epoch with unsettled recovery. | `available_at` | Stop timeout, cleanup retries, and recovery polling. |
| `mutation_recovery` | Due `AVAILABLE` registered reconciliation jobs for the matching inactive interrupted/reconciling Turn epoch with unsettled recovery, a recorded runtime stop, and successful stop job. | `available_at` | External-read timeout and recovery retry configuration, accounting for time previously spent awaiting cleanup. |
| `webhooks` | Due `PENDING` deliveries with remaining attempts. | `retry_at`, falling back to `received_at` | Ingress volume, processing time, and retry backoff. |
| `coordinator_results` | Due `AVAILABLE` result-ready jobs of the coordinator's result route with remaining attempts: published Turn results awaiting their consumption. | `available_at` | Result consumption polling and its 30-second retry delay after a released consumption. |
| `coordinator_effects` | Due, unclaimed `PENDING` coordinator effects that the effect worker would run now: the next effect of its Work Item's queue, never one queued behind a `PENDING` effect or behind a `FAILED` effect that blocks its active Attempt, and never a Turn stop while the Turn's submission is claimed. | `not_before`, falling back to `queued_at` | Effect worker polling, GitHub latency, and effect retry backoff, which doubles from one minute. |

Claimed rows are excluded even after lease expiry until recovery reclaims them; telemetry never reclaims leases.
Availability-age timestamps do not persist when a separate domain prerequisite became eligible, so ages can include time spent behind that prerequisite.
Counts and ages use one database snapshot and one statement timestamp, with negative ages clamped to zero.
Successful snapshots emit stable zero-valued categories; failed snapshots emit no durable gauges.
The aggregate query is tested with 20,000 retained rows in each of the job, mutation, and webhook-delivery history tables and 20,000 closed coordinator Work Items with their Attempts, activations, and effects, without a new index; production growth remains subject to the observation deadline.

### Names after translation

Every instrument exports its declared unit.
A backend that adds unit suffixes when it translates OTLP into Prometheus-style names, as the Prometheus and Mimir OTLP receivers do by default, gives these series, with their `_bucket`, `_sum`, and `_count` series, the following names:

| Instrument | Name with its unit |
| --- | --- |
| `omnigrex.operation.duration` | `omnigrex_operation_duration_seconds` |
| `omnigrex.work.oldest_pending_age` | `omnigrex_work_oldest_pending_age_seconds` |
| `omnigrex.mutation.oldest_unresolved_age` | `omnigrex_mutation_oldest_unresolved_age_seconds` |
| `omnigrex.agent_turn.prompt_duration` | `omnigrex_agent_turn_prompt_duration_seconds` |
| `omnigrex.tool.duration` | `omnigrex_tool_duration_seconds` |
| `omnigrex.storage.allocated` | `omnigrex_storage_allocated_bytes` |
| `omnigrex.storage.filesystem.capacity` | `omnigrex_storage_filesystem_capacity_bytes` |
| `omnigrex.storage.filesystem.used` | `omnigrex_storage_filesystem_used_bytes` |
| `omnigrex.storage.filesystem.free` | `omnigrex_storage_filesystem_free_bytes` |
| `omnigrex.storage.filesystem.available` | `omnigrex_storage_filesystem_available_bytes` |

Annotation units such as `{turn}` or `{inode}`, and the unit `1` of the `omnigrex.agent_turn.budget_utilization` histogram, add no suffix; counters keep their `_total` suffix.

### Series Budget

Histogram finite boundaries in seconds are `0.1, 0.5, 1, 5, 15, 60, 300, 900, 3600, 7200`.
For one resource identity and classic histogram translation:

| Component | Maximum series |
| --- | ---: |
| 9 operations × 5 outcomes | 45 |
| 9 histograms × (10 finite buckets + infinity bucket + sum + count) | 117 |
| 6 pending categories × count and age | 12 |
| Active turns and two unresolved-mutation gauges | 3 |
| 4 Attempt states | 4 |
| 15 Human Handoff causes × 6 roles | 90 |
| Observation failures | 1 |
| **Application subtotal** | **272** |

The calculation includes all possible outcome combinations even though attempt series appear only after observation.
Durable categories and the observation-failure counter emit zeros when healthy and empty.
The [step-budget extension](../reference/agent-metrics.md#extended-series-budget) and the [prompt, tool, and storage extension](../reference/agent-metrics.md#bounded-series-budget) add to this subtotal.
Inspect actual translation, histogram format, and metadata before accepting deployment.
Resource-label changes, including build versions, can temporarily retain multiple sets of series across updates of Omnigrex.
The 60-second interval reduces sample volume, not cardinality.
