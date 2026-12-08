# Architecture overview

[Contributor guide](README.md) · [Domain language](../../CONTEXT.md)

Omnigrex separates durable Workflow coordination from runtime-specific agent execution.
GitHub holds human-readable work and review artifacts; PostgreSQL holds the operational ledger, jobs, identities, and mutation/recovery state.

```text
GitHub webhooks -> durable intake -> Workflow coordination -> Agent Turn
      ^                                      |                  |
      |                                      v                  v
GitHub Apps <- trusted MCP capabilities <- scoped gateway <- Pi runtime
                                             |
                              Docker or Microsandbox backend
```

## Main boundaries

| Area | Responsibility |
| --- | --- |
| `cmd/omnigrex/` | Process composition, lifecycle, and operational commands |
| `internal/workflow/`, `internal/workflowaction/` | Code-defined Stage graph, state transitions, and durable effects |
| `internal/store/` | PostgreSQL ledger, jobs, leases, and forward-only migrations; legacy coordination policy and the PostgreSQL bindings of the execution platform ports |
| `internal/github/` | Apps, webhook intake behind a coordinator port, reads, and external mutations |
| `internal/turnexecution/` | Technical Agent Turn execution: idempotent Turn requests and cancellation, launch, prompt, Session coordination, stop and cleanup, technical result publication and delivery, and startup and periodic fencing of expired or unauthorized Runtime Processes, and reconciliation of the unknown mutations of fenced executions behind neutral ports; `internal/turnexecution/memory` is the neutral memory binding used by tests |
| `internal/agentturn/` | Legacy Agent Turn application: preparation, the legacy Turn source and launch hooks for execution, result consumption, settlement, and recovery |
| `internal/runtime/` | Runtime Profiles, neutral Session coordination (`session`), checked per-launch inputs (`turnlaunch`), the Pi adapter, and backend contracts/implementations |
| `internal/mcp/` | Generic MCP gateway: transport, authentication, explicit grant enforcement, per-Session mutation serialization, the neutral mutation ledger port, admission and drain, the per-tool hook contract, and the mutation reconciliation hook through which each capability resolves its own unknown mutations |
| `internal/mcp/github/`, `internal/mcp/clarification/` | Reusable capability groups: GitHub provider operations, and Work Item clarification over `internal/collaboration` |
| `internal/mcp/legacyworkflow/` | Legacy-Workflow tools and rules, the Role grant compiler, the PostgreSQL ledger binding of one Agent Turn lease, the PostgreSQL binding of mutation recovery jobs, and static composition of every tool group; `internal/mcp/memoryledger` is the neutral memory ledger binding |
| `internal/legacycoordinator/` | Legacy implementations of survivor ports that have no other home: the webhook coordinator, GitHub presentation workers, and Assignment collection |
| `internal/workspace/` | Repository preparation, captures, and publication |
| `agent/pi/` | Owned non-root runner, configuration/resource boundary, and fixtures |
| `.omnigrex/team/` | Repository Agent Profiles for Omnigrex dogfooding |

A Work Item has a Workflow and bounded Workflow Attempts.
Stage Assignments select durable Agent Participants with their own Agent Sessions and immutable Runtime Profiles.
An Execution Backend creates disposable environments; it does not own the business Workflow or durable conversation identity.
Repository code runs without GitHub credentials and reaches business capabilities through authenticated, scoped MCP.

## Execution platform and Workflow coordination

The Workflow coordinator decides which Agent Turn should run, interprets its outcome, charges budgets, and chooses continuation.
Today that coordinator is the legacy code-defined Workflow: `internal/workflow`, `internal/workflowaction`, `internal/agentturn`, and the coordination policy inside `internal/store`.
The execution platform in `internal/turnexecution` runs an already-authorized Agent Turn and reports technical facts; it never selects a Stage, reduces a Workflow, or starts another Turn because a result was unsuccessful.
The platform, `internal/runtime/session`, the Pi adapter, and the generic MCP gateway do not import the Workflow domain, the concrete Store, GitHub clients, Role Policy, or application Profile and instruction composition; dependency tests in `internal/runtime/execution` enforce this.
Composition in `cmd/omnigrex` binds their neutral ports to PostgreSQL adapters in `internal/store`, `internal/mcp/legacyworkflow`, and `internal/legacycoordinator`, and tests bind them to the memory bindings.
The surviving components never reach the legacy coordinator, directly or transitively, in any build variant; `internal/runtime/execution` enforces this boundary.

A **Turn request** is an idempotent durable request to execute an already-authorized Agent Turn in a specific Agent Participant and Agent Session.
The same request identity with the same canonical request returns the existing acceptance, a different request under that identity is a conflict, and a new request on a Session that still has an unfinished Turn is refused as busy.
Cancellation is a recorded request, not proof that execution stopped.
The legacy coordinator still admits its Turns through Agent Turn preparation; neutral Turn requests are admitted in PostgreSQL only under a legacy owner record in phase one.

The platform calls two application hooks on every launch, including retained-Session continuation: `LaunchMaterializer.Materialize` before Pi initialization returns checked Session and runtime inputs with current deployment guidance, and `PromptPreparer.Refresh` after runtime readiness returns a fresh fenced prompt context.
The legacy implementations live in `internal/agentturn`; Pi consumes only the checked inputs in `internal/runtime/turnlaunch`.

## Result protocol

An **execution-result checkpoint** is the immutable technical record of one Agent Turn and execution epoch: its prompt ending or error, closed mutation evidence, capture and stop references, and original execution authority.
It is not a Workflow outcome and does not release the Session or Workflow exclusion of its Turn.
Its identity is the Turn and execution epoch; there is no separate result identity.

When live execution has stopped, drained, and cleaned up, one transaction publishes the checkpoint with a result-ready Job on the Turn's registered result route, completes the execution Job, releases the execution slot, and transfers ownership out of the execution worker.
The Turn stays `SETTLING` and active until its result is consumed, so no other writer can bypass interpretation.
After expired-execution recovery, the stop or mutation-reconciliation acknowledgment that closes the last recovery barrier publishes the recovered result in the same way and reduces nothing.
Technical stop, recovery, and delivery acknowledgments never choose business continuation.
An exhausted stale-runtime stop or result-delivery Job, and a stop or mutation-reconciliation Job whose final attempt's lease expires, only keeps retrying and surfaces one non-reducing safety Human Handoff.
An acknowledged mutation-reconciliation exhaustion instead records the unknowable mutations `FAILED`, completes the Job, and publishes that fact with the recovered result, and the legacy result consumer applies the Human Handoff.

Every Turn result reaches its coordinator through one delivery path: a published technical result is claimed, heartbeated, released, and acknowledged through the neutral result delivery of its registered route, and every consumption records one receipt under the delivery lease.
The legacy result consumer records its receipt in the transaction of its settlement, terminal corroboration hand-off, or recovery policy.
The Workflow Reducer belongs to the legacy result consumer and other legacy coordinator boundaries, such as terminal corroboration and revalidation settlement under their verification-job lease, not to execution publication, recovery acknowledgments, or the generic MCP gateway.
Issue closure retires a pending result without reduction, and Assignment collection waits while a result is pending.
Startup refuses to run while active or pending work uses an unregistered route.
See [decision 0074](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md) and [decision 0075](../decisions/0075-deliver-every-turn-result-through-one-consumption-path.md).

## MCP gateway and capability groups

The generic gateway in `internal/mcp` authenticates each registration, enforces its explicit compiled tool grant, serializes mutations per Session, and reserves, completes, and replays mutations and records durable read evidence through the neutral `Ledger` port.
An empty grant never expands to a Role's full tool set; the legacy registrar compiles the Role grant explicitly.
Tool meaning lives in capabilities that implement the fixed hook contract in `internal/mcp/capability.go`: scope authorization, argument preparation and signing before reservation, mutation planning, execution, replay restoration, and rejection mapping.
Capabilities are grouped by who reuses them.
The GitHub providers and the clarification group are reusable by a later configurable coordinator; legacy-Workflow tools such as planning and report-blocked belong to the current Workflow.
The clarification group reaches GitHub comment publication only through a bound channel port, and neither reusable group imports legacy-Workflow tools.
In phase one both reusable groups still reach legacy collaboration and publication state through registration-bound ports backed by PostgreSQL; the [phase-one plan](../plans/omnigrex-2.0-phase-1-execution-platform.md#phase-two-first-configurable-coordinator) lists this and the remaining Workflow-keyed schema as phase-two debt.

## Publication-derived MCP reads

Turn token authority and mutation expected-head fences remain immutable.
Developer PR metadata, reviews/threads, checks, and Actions diagnostics instead use a separate read target derived from successful publication/open-PR mutations in the exact live Turn/epoch ledger.
The target advances after each durable publication and can include the PR opened during that Turn; it never follows an unrelated external push.
Acknowledged ancestor replays contribute ordered evidence unless publication recovery has already bound a verified starting head.
Each publication is validated against its own expected head; only a matching predecessor advances the read target.
Other fully validated historical rows leave the target unchanged, including older publications replayed after verified preparation repaired an existing Change Proposal to a later head.
Reviewer reads, Issue reads, handoff lookup, and mutation actions retain their original targeting rules.
See [decision 0038](../decisions/0038-derive-publication-read-targets-from-the-turn-ledger.md) for the authority boundary.

Collection responses identify the queried commit even when empty: `get_check_runs` retains `{head_sha, check_runs}` and extends it with bounded [required-CI evidence and target provenance](../reference/ci-evidence.md), `list_pull_request_reviews` returns `{head_sha, reviews}`, and `list_review_threads` returns `{head_sha, threads}`.
PR metadata identifies it in `head.sha`; existing CI diagnostic responses retain their head metadata.
These collection tools previously returned bare arrays; consumers must read the named collection field.

## Read the decisions behind a change

- [Visible versus execution state](../adr/0001-separate-visible-workflow-and-execution-state.md).
- [Orchestrator-owned Session control](../adr/0003-orchestrator-owns-session-control.md).
- [MCP-mediated capabilities](../adr/0004-mediate-agent-capabilities-through-mcp.md).
- [Independent GitHub App identities](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) and [operation-selected credentials](../adr/0009-select-github-app-credentials-by-operation.md).
- [Code-defined Workflow Definitions](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md), whose reducer-injection clause describes the legacy coordinator boundary and not the execution platform, and [Stage Assignments versus Participants](../adr/0008-separate-stage-assignments-from-agent-participants.md).
- [Technical result publication](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md) and [one result consumption path](../decisions/0075-deliver-every-turn-result-through-one-consumption-path.md).
- [Execution backend boundary](../decisions/0005-separate-execution-backends-from-coordination.md) and [Pi adapter](../decisions/0006-use-pi-through-an-agent-specific-adapter.md).
- [Repository Profile discovery](../adr/0011-discover-repository-agent-profiles-and-select-separately.md) and [working-checkout skills](../adr/0012-load-repository-skills-from-the-current-checkout.md).

Use the [decision index](../decisions/README.md) for status and supersession, and [plans](../plans/README.md) for accepted intent and delivery evidence.
Historical OpenCode/ACP designs do not describe the current Pi-only runtime.
