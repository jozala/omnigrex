---
status: accepted
---

# Separate visible workflow and execution state

[Decision 0106](../decisions/0106-own-work-items-in-omnigrex.md) supersedes this record in part: Omnigrex becomes the source of truth for Work Items, findings, and handoffs, and PostgreSQL stays the execution ledger; until milestone M8 delivers it, the behavior below stays.

In Omnigrex 2.0 (noted 2026-12-12) the execution ledger holds no Stage Assignments, which [decision 0082](../decisions/0082-keep-one-participant-per-workflow-and-agent-profile.md) dropped; an activation records the Agent Participant it runs.
[Decision 0084](../decisions/0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) keeps the rest of this record unchanged.

GitHub is the durable, human-visible source of truth for Work Items, Change Proposals, findings, and handoffs, while PostgreSQL is the authoritative execution ledger for webhook deliveries, attempts, assignments, sessions, turns, tool calls, leases, and retries.
Using GitHub alone would make duplicate delivery, concurrent work, and crash recovery unsafe, while using PostgreSQL alone would hide workflow state from the project's normal collaboration interface.

## Consequences

Every externally visible transition must update GitHub idempotently, and every GitHub mutation must tolerate its webhook arriving before or after the corresponding internal operation completes.
The orchestrator must reconcile the two representations rather than assume a distributed transaction exists.
Opaque runtime state may be garbage-collected, but PostgreSQL Workflow and execution metadata remains as the operational history.
