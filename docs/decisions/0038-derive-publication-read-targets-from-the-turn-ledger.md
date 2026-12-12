---
status: accepted
date: 2026-10-24
decision-makers: [Omnigrex implementation agent]
---
# Derive publication read targets without rebinding Turn authority

## Context

A Developer can publish multiple commits and open a Change Proposal within one Agent Turn, but the starting authority can contain neither that head nor that Pull Request.
Frozen reads prevent inspection of the Developer's own published work, while following the branch's current tip would authorize unrelated external pushes.
The publication planning maps already track progress but cannot independently establish durable read access after backend reconstruction or mutation replay.

## Decision

Keep token authority, mutation scopes, expected-head fences, and Reviewer targeting unchanged.
For Developer PR and CI reads, derive a separate observation target from successful publication/open-PR mutations recorded for the exact live Turn and execution epoch.
Validate the repository/branch resource, ordered expected-head chain, captured publication tip, and PR result identity before using that evidence.
Include durably acknowledged ancestor replays, not arbitrary prior mutations.
Validate each acknowledged publication against its own expected head, but advance the read target only when that expected head equals the current target.
Fully validated historical rows whose expected head does not match the target do not change it or disable reads, including older publications acknowledged after verified preparation repaired an existing Change Proposal to a later head.
When recovery has already bound a verified publication as the starting scope, exclude historical replays from this derivation so they cannot roll the observation target backward.
Do not use GitHub's current branch tip or process-local publication maps to grant read access.

## Rationale

Changing the token scope in place would blur immutable authority and derived progress and risk changing mutation fencing or Reviewer behavior.
Using only memory would lose successful publication evidence on reconstruction and obscure replay provenance.
The existing durable ledger and replay acknowledgements provide ordered evidence without a new mutable authority table or Agent-selected PR/SHA arguments.

## Consequences

Each Developer publication-bound read snapshots the live ledger and identifies its queried SHA in its result, including empty check collections.
PR reads reject a changed external head rather than following it, while CI reads can still inspect the exact published commit.
Pending or ambiguous mutations grant no additional access; missing ledger evidence fails closed.
Issue reads and mutation actions retain their existing scopes.
Revision for Work Item 168: handoff lookup follows the same validated publication-derived PR/head target, selecting only the exact Workflow/repository/PR/head with no older-head fallback.
The four PR collaboration reads return successful `{"status":"no_pr_target"}` only after validating admission and publication evidence when no authorized target exists, without changing the settlement association boundary in [decision 0042](0042-associate-publication-at-turn-settlement.md).

## Links

- [Work Item 115](https://github.com/jozala/omnigrex/issues/115).
- [MCP capability boundary](../adr/0004-mediate-agent-capabilities-through-mcp.md).
- [Scoped CI diagnostics](0023-scoped-ci-failure-diagnostics.md).

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
Omnigrex 2.0 keeps the publication-derived read targets of this decision.
The Work Item 168 revision no longer applies: [decision 0086](0086-hand-off-between-stages-only-through-stage-outcomes.md) removed `get_handoff`, so there is no handoff lookup.
The settlement association boundary of [decision 0042](0042-associate-publication-at-turn-settlement.md) that the last Consequence names is replaced as the 2.0 section of that decision states.
