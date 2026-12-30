---
status: Accepted; supersedes 0004; amended by 0092
date: 2026-12-11
decision-makers: [Mariusz]
---
# Hand off between Stages only through Stage outcomes

## Context
[Decision 0004](0004-publish-handoff-summaries-before-continuing.md) published the summary that a Developer gave `request_review` as an idempotent Pull Request comment, held the next Stage until that publication was confirmed, and let later Turns read the latest summary through `get_handoff`.
Under the configurable coordinator, an agent ends its Stage by declaring an outcome through `complete_stage` with a summary ([decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md)), and the next Stage starts only from a trigger, such as an `omnigrex_event` that the outcome emits ([decision 0079](0079-activate-stages-only-through-explicit-triggers.md)).
The built-in Role Policy therefore stopped granting `request_review` and `get_handoff`, yet the GitHub capability group still served both tools through its Workflow and Handoffs ports and a PostgreSQL handoff reader that nothing consumed.
The phase-two plan assigns their removal, with a record superseding decision 0004, to slice F2d (plan sections 6.4 and 9), which Mariusz approved.

## Decision
Omnigrex offers no `request_review` or `get_handoff` tool, and the GitHub provider has no Workflow or Handoffs port: a grant that names either tool fails registration like any unknown tool.
A Turn hands its work to the next Stage only by declaring an outcome through `complete_stage`.
The outcome's summary reaches the next Stage as its `event` input, and a Definition that wants it visible on GitHub publishes it with a `github_comment` action of the outcome, which runs as a durable effect job whose exhausted retries escalate to Human Handoff unless the action sets `ignore_failure` (plan Q14).
The next Stage does not wait for that comment.
This supersedes decision 0004.

## Rationale
One way to end a Stage keeps the Definition the complete description of the process; decision 0080 replaced the Role-specific terminal tools with one generic `complete_stage`, and a second handoff tool beside it would bring them back.
Unused tools kept a reachable mutation path with its own reservation, publication, replay, and recovery code that had to stay correct and secure without any consumer.
Keeping them for a later consumer was rejected: a future need is a new outcome kind or action, which the registries already support.
Holding the next Stage for a confirmed comment was not carried over, because the summary is already durable with the accepted outcome and the next Stage reads it from there, so the comment is a visible effect rather than the handoff itself.

## Consequences
The Pull Request shows a handoff summary only when the Workflow's Definition publishes one; slice V8 of the phase-two plan lets a `github_comment` action follow its template with the sanitized summary.
A GitHub outage delays only that comment, not the next Stage.
No migration is needed, since the configurable coordinator starts from a clean baseline ([decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md)).

## Links
- [Phase-two plan, section 9](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#9-decision-records-to-write)
- [0080: Declare Stage outcomes through `complete_stage` with verified evidence](0080-declare-stage-outcomes-with-verified-evidence.md)
