---
status: accepted
date: 2026-11-10
decision-makers: [Omnigrex Developer]
---
# Return definite resolution rejection as an expected result

Since [decision 0114](0114-show-agents-the-refusals-of-omnigrex.md), only bridges of earlier Agent Images mask the refusals of Omnigrex; this result stays an ordinary one for all of them.

## Context

Work Item 197 exposed invalid mixed-round evidence as an opaque Pi tool failure despite a sufficient current human answer.
Retained Participants use pinned bridges which mask tool errors but pass ordinary result content, as described in [0059](0059-return-durable-checkpoint-nonpublication.md).

## Decision

Return structured `recorded: false`, `application: not_applied` results for domain resolution validation rejection.
Keep exact question scope and correction rules unchanged.
Expose canonical structural reason codes and one-based submitted batch/evidence positions, never raw human text or unrestricted dependency errors.
Persist operation-specific rejection evidence under the same locked transaction as validation, before returning definite non-application.
A failed or ambiguous commit remains unknown, even when validation rejected in memory.
Recovery consults the exact operation receipt; absence is not proof of rejection.
Replay returns the recorded result; corrected arguments require a fresh identity only after definite rejection.

## Rationale

An expanded error allowlist would not fix retained bridges without rebinding their images.
Ordinary results preserve compatibility while requiring consumers to inspect resolution semantics rather than transport success.
A durable rejection receipt closes the lost-acknowledgment window without manufacturing resolution origin evidence or weakening historical correction fences.

## Historical proposal prerequisites

Extend the existing [checkpoint non-publication contract](0059-return-durable-checkpoint-nonpublication.md) to stale effective historical interpretations.
Persist structural round/question/evidence/correction references in the exact-operation rejection receipt under the reservation transaction; expose no source bodies or interpretation text.
A correction to an input may stale several interpretations, including substantively unchanged decisions outside the current round.
The agent must explicitly reconcile all affected interpretations against existing evidence; application code must not infer unchanged meaning or remove the historical fence.
Current-round resolution and complete input assessments are not substitutes for those interpretations.
Exact replay stays rejected after reconciliation; a fresh complete pair uses a new identity only after definite rejection.
Ambiguous commits remain unknown and require exact-operation recovery.

Following [0056](0056-bound-collaboration-prompt-projections.md) and [0058](0058-retain-paired-planning-checkpoints-in-collaboration.md), keep the full immutable rejection in durable state but limit its complete compact-JSON agent-facing result to 16 KiB, reserving room for JSONB replay whitespace and outer MCP/Session escaping.
Return a deterministic prefix, total decision count and exact receipt identity with continuation for every remaining prerequisite; even one oversized decision must fall back to lossless chunked retrieval.
Extend `get_collaboration_record` with the `planning_rejection` collection and required `rejection_id` for this operation-bound read, scoped to the Workflow and Participant and available immediately in the rejecting Turn.
Reuse 4096-character JSON-text chunks, fingerprints and index/offset continuation; unlike frozen history indices this is a read of a named immutable receipt, not a live history listing or proof inferred from absence.
Reading the receipt neither reconciles interpretations nor weakens publication fences.
Increasing Pi's entry limit, truncating the stored receipt, or returning the entire list would break retained-Session compatibility or omit prerequisites.

## Consequences

Developer, Reviewer and Planner share the same nonterminal result contract.
Agents can correct internal evidence selection without requesting another valid human answer or allocating implementation work.
No automatic production recovery, ledger repair or new Workflow transition is authorized.

## Links

- [Work Item 197](https://github.com/jozala/omnigrex/issues/197).

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
Omnigrex 2.0 keeps definite resolution rejection with its durable receipt and exact replay.
The section "Historical proposal prerequisites" no longer applies, together with the `planning_rejection` collection of `get_collaboration_record`, because [decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) deleted the planning tools until milestone M6 of the [phase-two plan](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md).
The Developer and the Reviewer share the result contract; the built-in Planner Role Policy still exists, but it grants no clarification tools, the repository template defines no Planner Stage, and the Planner milestone M6 is deferred.
