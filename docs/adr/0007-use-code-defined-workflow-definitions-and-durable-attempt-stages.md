---
status: superseded
---

# Use code-defined Workflow Definitions and durable Attempt Stages

Superseded by [decision 0078](../decisions/0078-own-workflow-definitions-in-the-repository.md): Workflow Definitions are repository-owned, and every Attempt runs on its own Definition snapshot.
The record below preserves the rationale of the removed legacy coordinator.

Every deployment constructs one immutable Workflow Definition in code.
The Definition owns stable Stage IDs, Stage-to-Role bindings, accepted Agent Turn purposes, outcome transitions, and per-Stage review limits.
Workflow Attempts persist their current Stage and per-Stage review usage, but they do not persist a Definition ID, version, or snapshot.

## Consequences

The Workflow Reducer is constructed from the deployment Definition and injected into persistence and event-processing boundaries.
For Agent Turn results, live and recovered, this clause is partially superseded by [decision 0074](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md): execution and recovery acknowledgments publish a technical result, and only the legacy result consumer applies the reducer to it.
The clause still describes the retained legacy coordinator persistence boundary; it is not the contract of the execution platform (`internal/turnexecution`) or the generic MCP gateway (`internal/mcp`), which never receive the reducer.
Agent Turns record their Stage so retries, recovery, settlement, and audit do not infer responsibility from mutable Workflow state names.
Startup validates every referenced Role and Role Policy before work is accepted.
Repository-specific Agent Profile discovery and selection are validated against the exact default-branch commit during preflight and Agent Turn preparation, as described in [ADR 0011](./0011-discover-repository-agent-profiles-and-select-separately.md).
An incompatible Definition change that leaves durable state without a known Stage or outcome fails closed into Human Handoff rather than guessing a transition.
Operators must coordinate incompatible code changes with a database reset or an explicit data migration.
