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
| `internal/store/` | PostgreSQL ledger, jobs, leases, and forward-only migrations |
| `internal/github/` | Apps, webhook intake, reads, and external mutations |
| `internal/turnexecution/` | Technical Agent Turn execution: idempotent Turn requests and cancellation, launch, prompt, Session coordination, stop and cleanup, technical result publication and delivery, and startup and periodic fencing of expired or unauthorized Runtime Processes behind neutral ports; `internal/turnexecution/memory` is the neutral memory binding used by tests |
| `internal/agentturn/` | Legacy Agent Turn application: preparation, the legacy Turn source for execution, result consumption, settlement, and recovery |
| `internal/runtime/` | Runtime Profiles, Sessions, Pi adapter, and backend contracts/implementations |
| `internal/mcp/` | Scoped capability authorization and trusted mutation handling |
| `internal/workspace/` | Repository preparation, captures, and publication |
| `agent/pi/` | Owned non-root runner, configuration/resource boundary, and fixtures |
| `.omnigrex/team/` | Repository Agent Profiles for Omnigrex dogfooding |

A Work Item has a Workflow and bounded Workflow Attempts.
Stage Assignments select durable Agent Participants with their own Agent Sessions and immutable Runtime Profiles.
An Execution Backend creates disposable environments; it does not own the business Workflow or durable conversation identity.
Repository code runs without GitHub credentials and reaches business capabilities through authenticated, scoped MCP.

Every Turn result reaches its coordinator through one delivery path: a published technical result is claimed, heartbeated, released, and acknowledged through the neutral result delivery of its registered route, and every consumption records one receipt under the delivery lease.
The legacy result consumer records its receipt in the transaction of its settlement, terminal corroboration hand-off, or recovery policy.
See [decision 0075](../decisions/0075-deliver-every-turn-result-through-one-consumption-path.md).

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
- [Code-defined Workflow Definitions](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md) and [Stage Assignments versus Participants](../adr/0008-separate-stage-assignments-from-agent-participants.md).
- [Execution backend boundary](../decisions/0005-separate-execution-backends-from-coordination.md) and [Pi adapter](../decisions/0006-use-pi-through-an-agent-specific-adapter.md).
- [Repository Profile discovery](../adr/0011-discover-repository-agent-profiles-and-select-separately.md) and [working-checkout skills](../adr/0012-load-repository-skills-from-the-current-checkout.md).

Use the [decision index](../decisions/README.md) for status and supersession, and [plans](../plans/README.md) for accepted intent and delivery evidence.
Historical OpenCode/ACP designs do not describe the current Pi-only runtime.
