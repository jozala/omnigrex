# Agent Turn and storage metrics

[Reference](README.md) · [Application observability](../observability/application.md)

These metrics describe the prompts and tools of agents, their step budgets, and the storage that they use.
The metrics of the queue, the operations, and the Work Items are in [Application observability](../observability/application.md#metrics).

## Agent Turn step-budget metrics

The orchestrator consumes runtime-neutral Agent Events from the live Pi RPC path through the same optional OpenTelemetry provider.
Pi contains no exporter or telemetry credentials.
The owned budget module remains the only iteration counter; failed/cancelled requests and the reserved summary iteration retain the [step-budget accounting semantics](agent-step-budgets.md).

| Instrument | Kind / unit | Dimensions | Meaning |
| --- | --- | --- | --- |
| `omnigrex.agent_turn.step_limit` | Histogram / `{iteration}` | `role` | Effective finite ceiling, once per observed prompt ending; never a label. |
| `omnigrex.agent_turn.model_iterations` | Histogram / `{iteration}` | `role`, `budget_mode`, `completeness` | Admitted iterations including summary; partial counts are lower bounds. |
| `omnigrex.agent_turn.budget_utilization` | Histogram / `1` | Same | Per-Turn consumed/limit ratio, finite budgets only. |
| `omnigrex.agent_turn.budget_observations` | Counter / `{turn}` | Same plus `termination` | Usage coverage and runtime ending, including unknown usage. |
| `omnigrex.agent_turn.budget_summary` | Counter / `{turn}` | `role` | Summary-only entry, independent of completion verdict. |

Role is `DEVELOPER`, `REVIEWER`, `PLANNER`, `DISPATCHER`, or `unknown`, never a Profile name.
Budget mode is `finite`, `unlimited`, or `unknown`; completeness is `complete`, `partial`, or `unknown`.
Unknown usage produces a coverage counter but no synthetic zero usage or ratio; known finite configuration can still produce a ceiling value.
Unlimited budgets expose actual usage without a fabricated ceiling or utilization.
Termination is `completed`, `failed`, `cancelled` (including caller deadline), `transport`, or `unknown`; this is the runtime prompt ending, not the Work Item verdict.
Missing final observation leaves a partial lower bound even when the last known value is zero.
An orchestrator crash can prevent even the coverage counter: compare with durable active Turns and diagnostics, not an assumed complete usage ledger.

Usage/limit histogram boundaries are `1, 2, 5, 10, 20, 50, 100, 200, 500, 1000` iterations.
Utilization boundaries are `0.1, 0.25, 0.5, 0.75, 0.9, 1`.
The utilization histogram aggregates equally weighted per-Turn ratios; sum/count is mean per-Turn utilization, not total consumed divided by total allowance.
Filter `completeness=complete` for exact usage distributions and inspect partial distributions separately.
High complete utilization and rising summary entry indicate pressure; ordinary low-utilization early completion does not imply a constraining ceiling.
Compare summary entry and correlated settlement logs before increasing ceilings; rising `transport`/`failed` endings call for a different investigation.
Use correlated logs for individual configuration values and Turn/Session/Participant identities.
No raw provider/tool content, arbitrary metadata, credentials, summaries, Profile names, repository names, or domain IDs are metric attributes.

### Delivery and retention

Delivery is best-effort live observation, not durable or exactly-once accounting.
The adapter validates the six-field schema (1024-byte data bound, closed fields, safe integer ranges and monotonic lifecycle); the full control-frame bound remains 1 MiB.
Critical completion/exhaustion evidence remains independent in the adapter's outcome snapshot and in the settlement evidence.
A separate one-slot coalescing observation queue cannot displace critical events; consumers may lose intermediate observations without changing enforcement.
The orchestrator uses the final critical snapshot to recover missed summary pressure and usage.
Each per-prompt consumer retains only two flags, deduplicates summary and final usage within that lifetime, and records SDK aggregates without network export waits.
Disabled or failing export does not change settlement or enforcement.
The metric consumer adds no exporter to the critical path of event delivery.
History Replay emits separate `history_*` events, never live budget observations; it neither reconstructs the counter nor duplicates metrics.
No observations are appended to Pi Session history, avoiding per-iteration persistence and additional retained volume.
Abrupt orchestrator death, exporter failure, and uncertain settlement acknowledgement can lose samples, including summary counts.

### Extended series budget

The 272-series subtotal is the baseline without the step budget.
This extension adds at most 595 classic series per resource: 175 coverage categories (5 Role categories × 7 mode/completeness combinations × 5 terminations), 260 usage series (20 combinations × 13), 65 finite-ceiling series (5 × 13), 90 ratio series (10 × 9), and 5 summary counters.
The seven coverage combinations are finite/unlimited with complete/partial/unknown usage, plus unknown mode and unknown usage.
The step-budget subtotal is **867** (272 + 595).
The [prompt, tool, and storage extension](#bounded-series-budget) defines the combined target.
Termination is deliberately excluded from histogram dimensions; compare ending-category counts and correlated logs rather than individually joining aggregate histogram samples.
Resource identity churn still multiplies retained backend series.

## Prompt, tool, and storage observations

They use the same exporter; recording is synchronous SDK aggregation, independent of trace sampling and without network waits in prompt processing, lease handling, settlement, or cleanup.
No Pi exporter, credentials, public scrape endpoint, OTel log route, or new service identity is added.
Like budget observations, these are best-effort samples, not durable accounting; process death and failed export lose observations without recovery or replay-derived metrics.

### Prompt boundary and provenance

`omnigrex.agent_turn.prompt_duration` is a histogram in seconds with the operation duration buckets.
It surrounds only the `Prompt` call: submission through the returned terminal outcome includes model work, tools, compaction, and internal waits, but excludes launch and subsequent finalization/cleanup.
Its only dimension is `boundary`: `runtime_terminal` when a terminal outcome is returned without a transport/caller error, otherwise `caller_return`.
A cancellation/error return does **not** establish when guest execution stopped.
This does not change durable `started_at` or `agent_turn.execute`, which still measures the acquired execution attempt including launch, cleanup, and finalization.
These nested/overlapping durations are not additive.

Execution traces and correlated completion logs include the Turn's original Profile source commit and retained source SHA-256, exact Participant Runtime Profile name/version/content hash/image, Role, Stage, and purpose.
The original source hash is **not** recalculated from decoded snapshot JSON.
Pi preparation adds `configured_model` and `configured_thinking`; successful model validation adds `effective_model` and allowlisted `effective_thinking` without an extra runtime request.
Prompt processing also records the retained configured step-budget value when available, not as a metric label.
Runtime launch adds backend family, configured memory bytes and PID limit; these are configuration, not observed usage or proof of enforced effective resources.
There is no instruction-read manifest, payload inspection, or hash of credential-bearing launch configuration.
These allowlisted fields and identities belong only in correlated traces/logs, never metric or Loki stream labels.

### Shared tool producer contract

| Instrument | Kind / unit | Dimensions |
| --- | --- | --- |
| `omnigrex.tool.calls` | Counter / `{call}` | `layer`, `tool`, `outcome` |
| `omnigrex.tool.duration` | Histogram / seconds | `layer`, `tool` |

`telemetry.RecordTool(ctx, layer, name, outcome, duration)` records **one observed ending**, not a start/end pair or exactly-once call ledger.
`duration` is an optional `*time.Duration`; nil or negative omits the duration sample, never substitutes zero.
Observed interrupted calls can contribute cancelled/timeout counts with missing duration; do not fabricate success for calls without terminal evidence.
The producer owns event validation and when it has enough evidence to record; there are no per-call pairing maps or recovery of missed events.
Outcomes use the same five bounded operation values.
Duration uses the same ten finite operation buckets and omits outcome to avoid the histogram cross-product.

Layers are `mcp_server` (orchestrator admitted execution including gate waits and durable finalization), `mcp_client` (runtime-observed client waiting), and `native` (runtime native tools).
They are independent populations: server execution may outlive client waiting, and neither counts nor durations should be summed/merged across layers as one population.
Server recording reuses `mcp.tool.execute` completion without changing admission, authorization, validation, cancellation, detached mutation lifetime, or finalization; pre-admission rejections remain excluded.
`KnownMCPToolName(name)` checks the fixed 25-name MCP vocabulary, tested against the authorized catalog; native names are only `read`, `edit`, `write`, `bash`, `grep`, `find`, `ls`.
Unknown external/model-supplied names, layers, or outcomes are discarded, not normalized into new series.
The [live runtime producers](#live-runtime-producers) supply client/native events through the same live boundary.

### Mounted-storage sampling and runtime seam

| Instrument | Kind / unit | Dimensions | Meaning |
| --- | --- | --- | --- |
| `omnigrex.storage.observations` | Counter / `{observation}` | `resource`, `status` | Observed collection attempts, not a completeness ledger. |
| `omnigrex.storage.allocated` | Histogram / bytes | `resource`, `status` | Allocated directory blocks observed, including directory metadata; complete/partial samples only. |
| `omnigrex.storage.filesystem.capacity` | Histogram / bytes | None | Backing filesystem block capacity samples. |
| `omnigrex.storage.filesystem.used` | Histogram / bytes | None | Observed filesystem block consumption from the live runtime; not directory allocation. |
| `omnigrex.storage.filesystem.free` | Histogram / bytes | None | Free blocks, including reserved blocks. |
| `omnigrex.storage.filesystem.available` | Histogram / bytes | None | Blocks available to an unprivileged caller. |
| `omnigrex.storage.filesystem.inodes` | Histogram / `{inode}` | None | Backing filesystem inode capacity samples. |
| `omnigrex.storage.filesystem.free_inodes` | Histogram / `{inode}` | None | Free inode samples. |

Storage histogram finite boundaries are `0, 1048576, 16777216, 268435456, 1073741824, 17179869184, 274877906944, 1099511627776`.
These broad shared buckets bound cost, not precise capacity quantiles; sum/count gives the mean sampled value, **not a current fleet total**.
Directory allocation and filesystem block use differ, especially for open-but-unlinked files.
Filesystem capacity is shared, not exclusive Participant capacity or a quota; never sum capacity samples across Participants or polls.

The background cache monitor initially retains its five-minute configured cadence.
Discovery unions configured workspace, runtime-state and mise backing roots, including idle retained Participant directories without starting an environment or invoking cleanup/inventory APIs.
Each backing root is discovered independently: a failed root records its resource categories as `unavailable` without discarding IDs from healthy roots or preventing later roots from being discovered.
Enumeration errors and non-`ENOENT` child-lookup failures also make discovery incomplete, while retaining IDs already discovered successfully; a readable but non-searchable root must not appear empty.
Absence-based pruning of retained scans and cache-warning state requires complete discovery; incomplete discovery does not establish that an undiscovered Participant was removed.
For both supplied Docker and Microsandbox mappings, exact `assignment-<Participant UUID>` directories map to `workspace`, `runtime-state`, `mise`, and `tool-data` under those roots.
The four persistent categories are `workspace`, `state`, `mise`, and `tool-data`; the latter includes assignment caches **and** Turn scratch, while mise covers the whole mounted installation tree.
No default path or Docker-daemon host path is used and no Participant is rebound.
Backend capacity is sampled from safely opened descriptors, once per device per poll, without Participant/category labels; independent polls and instances can still repeat samples.
A failed statfs omits capacity samples; it does not become zero free space.

The scanner reuses metadata-only descriptor-relative no-follow traversal, ownership/device checks, bounded depth/hardlink tracking, 500,000-entry steps, 30-second per-Participant budgets, and at most four retained mounted-tree scans in addition to the independent four cache-warning scans.
Discovery has a 2,000-Participant rotating poll budget.
It never reads file contents or exports filenames, repairs permissions, pauses agents, captures workspaces, reclaims leases, or performs retention/eviction.
Filesystem syscalls cannot be preempted by context cancellation; observations remain off the Agent Turn critical path.
The threshold of the tool-cache warning and the retention cleanup are independent of these samples.

Statuses are `complete`, `partial`, `missing`, or `unavailable` (including inaccessible/unsafe roots and exhausted concurrent-scan capacity).
A completed empty tree contributes an actual allocation sample (directory metadata may use blocks); missing/unavailable observations contribute **no usage sample**.
Partial samples are cumulative progress from a resumable traversal and can overlap across polls; do not sum them.
Completed concurrent traversals are neither atomic snapshots nor necessarily lower bounds at completion; replacement invalidates retained scan state on the next root check.
There is no exact fleet-total, collection-percentage, per-Turn peak/growth, retained measurement ledger, or measurement recovery protocol.
There is no per-owner observation-age gauge: the status counter indicates sampled collections but cannot establish freshness of every retained Participant; collection/export absence must remain unknown.

The runtime companion may call `RecordStorage(ctx, resource, status, allocated)` for fixed `tmp` and `run-pi-agent` categories only; host scans never measure those temporary mounts.
Nil allocation is required when unavailable/missing; only observed complete/partial values may be supplied, including actual zero.
`RecordFilesystem` accepts optional nonnegative finite numeric samples, independently omitting unavailable values; producers must avoid duplicate shared-capacity samples within one collection.
The live runtime producer uses small typed neutral observations, not a universal telemetry abstraction.
VM-root space including `/var/tmp`, host-only Workspace Captures/native log archives, and whole-host monitoring are excluded.

### Bounded series budget

This extension adds at most **1274** classic series: 57 authorized layer/tool pairs (at most 25 MCP tools on the `mcp_server` and `mcp_client` layers, of which the current vocabulary has 25, `complete_stage`, `create_work_item`, `get_plan`, and `list_work_items` included, and 7 native tools) × (5 counters + 13 histogram series) = 1026; two prompt boundaries × 13 = 26; six resources × four statuses = 24; six resources × two usable statuses × 11 allocation histogram series = 132; six filesystem histograms × 11 = 66 (including the live runtime used-byte extension).
The combined application ceiling is **2141** (867 + 1274), and the target of [decision 0103](../decisions/0103-count-the-dispatcher-role-in-a-2150-series-target.md) is **2150**, which leaves 9 series for backend metadata.
Executable tests enumerate all combinations and exercise SDK view/filter retention; arbitrary labels remain disallowed.
Resource identity churn and backend translation can multiply retained series and must be inspected during deployment.

### Live runtime producers

The owned Pi runner preserves each observed `tool_execution_end` as bounded native/client evidence in the activity Agent Event.
The orchestrator's per-prompt observer calls the shared tool recorder; no start/end pairing, deduplication, new open spans, or trace-header propagation is introduced.
Native tools are the seven fixed names above; registered `omnigrex_` MCP wrappers map to the same fixed MCP vocabulary with `layer=mcp_client`.
Unknown names or missing/non-boolean final error flags omit the observation.
Pi's final `isError` maps only to `success` or `failure`, not an inferred cancellation, validation, or transport cause.
Bounded call IDs (ASCII alphanumeric, underscore or hyphen, at most 128 bytes) are diagnostic metadata only, never metric attributes.
Duplicate endings can count twice, unmatched endings count independently, and missing endings count nothing; none require a recovery ledger.
Each prompt has its own consumer and queues; History Replay does not emit live tool/storage observations.

The pinned Pi SDK supplies optional monotonic `durationMs` around `tool.execute()`.
This excludes preflight/validation, waiting before execute, post-hooks, and transport delivery.
Only finite numeric values from zero through 86,400,000 ms are accepted, independently of the final error flag.
Missing, null, negative, oversized or malformed timing omits the duration sample, never supplies a zero or uses `AgentEvent.ObservedAt` as execution timing.
Native/client measurements and admitted MCP server measurements are separate populations and must not be summed; detached server work can outlive client waiting.

One asynchronous sampler calls Node's `statfs` for `/tmp` and `/run/pi-agent` sequentially, at startup and approximately every 60 seconds while the owned RPC process lives.
At most one collection is outstanding; a slow or hung syscall skips subsequent collections without blocking JavaScript input/cancellation or launching helper processes.
It never enumerates paths or reads credential bodies and never runs monitoring through prompt RPC commands or backend exec APIs.
A small optional frame is skipped under stdout backpressure; a separate one-slot coalescing adapter queue cannot displace critical events or the independent budget queue/snapshot.
Malformed optional data is dropped, and unavailable fields remain absent.
No terminal sample, acknowledgement, restart recovery, or measurement-driven settlement is required.
Filesystem sink delivery is independently single-flight across the connection lifetime, not just its queue or one prompt.
The adapter never waits for a filesystem sink callback or treats its rejection as backpressure; later optional samples are dropped while that callback is outstanding.
Prompt exit cancels the delivery context without joining the callback, so a sink ignoring cancellation can retain at most one optional callback per connection, even across later prompts or connection close.
Sinks must support concurrent optional/critical callbacks and preserve the event's original correlation; a late optional callback must not be relabeled as another Turn.
The orchestrator skips filesystem recording/forwarding when its delivery context is already cancelled.
Critical and budget events still use their original serial emitter and rejection/deadline semantics; ordinary critical framing/backpressure remains unchanged.

Temporary samples record fixed `tmp`/`run-pi-agent` collection statuses through `RecordStorage`, **without** directory allocation values.
Filesystem histograms receive actual block capacity, used (`blocks - bfree`), free, available, inode capacity and free inode values, where supported.
`omnigrex.storage.filesystem.used` is an additional byte histogram with the same storage buckets and no dimensions, adding 11 classic series, which the bounded series budget above includes.
Like the prerequisite's capacity histograms, these distributions have no mount/Participant labels and cannot be interpreted as current per-mount gauges or added across collections.
The two temporary mounts are separate filesystems in the owned Docker and Microsandbox contracts; the runtime never samples host backing directories or configured mount sizes as substitutes.
Open-but-unlinked allocations remain visible in filesystem usage even though directory listings would miss them.
Unsupported statistics are unavailable, not zero; failed collection contributes no filesystem sample.

`AgentEvent.ObservedAt` is transport arrival time for diagnostics; exported histogram points follow SDK collection timestamps.
There is no retained last-value gauge to leave looking current after process termination.
Treat collection/export silence as unavailable coverage after allowing for the sampling/export cadence and ingestion delay, not as zero use/free space.
No inactive environment is launched to collect temporary statistics, and no Session capability or immutable image/resource binding is changed to obtain coverage.
Token/provider usage, first-token timing, VM-root `/var/tmp`, per-file measurement, and live deployment acceptance remain excluded.
