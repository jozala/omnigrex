---
status: accepted
date: 2026-11-27
decision-makers: [jozala]
---
# Separate Human Handoff communication from authority

## Context

A flattened diagnostic cannot reliably communicate human intervention and material uncertainty while keeping supporting evidence out of the main comment.
Allowing agent prose to define continuation would confuse a reported recommendation with the Orchestrator's Workflow authority.

## Decision

Use a small optional communication context in the existing blocked terminal intent, settlement and durable publication job.
The agent reports explanation, intervention, observations, completed work, uncertainty and flexible evidence.
The Orchestrator renders authoritative artifact association and continuation separately, with source observation heads retained across tracking-only changes.
No transition or qualification policy reads context prose.

Preserve lightweight safe Markdown only in this bounded communication path; keep the diagnostic sanitizer unchanged.
Only the Orchestrator owns expandable HTML and operation markers.
Retain minimal missing-context fallback and deterministic recorded-operation recovery, not version negotiation or a compatibility framework.

## Rationale

A single unrestricted string hides required actions among diagnostics, while a generic report schema or executable recovery language introduces unnecessary policy and compatibility surface.
Existing durable jobs already provide revision fences, retry reconciliation and stale-effect cleanup.
An additive optional value reuses those guarantees without a mutable handoff table or historical rewrite.

## Links

- [Work Item 235](https://github.com/jozala/omnigrex/issues/235), accepted pair P1 and decision response A1.
- [Implementation notes](../plans/action-first-human-handoffs.md).
- [Explicit activation](0021-activate-from-current-change-proposal.md).
- [Tracking without resuming](0022-track-heads-without-resuming-work.md).
- [Exact predecessor carry-forward](0052-carry-current-handoff-publication-across-tracking-revisions.md).

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
Omnigrex 2.0 keeps the rule that no transition or qualification policy reads agent prose, and it replaces the communication mechanism.
Instead of an optional communication context in the blocked terminal intent, an agent blocks with `complete_stage(blocked, summary)`, and the bounded summary is the Human Handoff's reason ([decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md)).
Instead of an Orchestrator-rendered artifact association and continuation, the Definition's `on_handoff` hook actions publish the Handoff comment ([decision 0083](0083-own-workflow-states-and-project-them-on-github.md)), which may append the Handoff's cause and the agent's summary as quoted, neutralized text instead of safe Markdown ([decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md)); the template's comment says how to resume.
Since [decision 0106](0106-own-work-items-in-omnigrex.md), Omnigrex posts that notice itself.
Entries 2 and 11 of the [divergence map](../../internal/scenario/testdata/baseline/DIVERGENCES.md) record the changed comment text.
