---
status: Accepted; amends 0003; comment filter clause and Issue body bound superseded by 0094; amended by 0108 and 0109
date: 2026-12-12
decision-makers: [Mariusz]
---
# Inline bounded Stage inputs and the resume context, and keep Stage-independent guidance in the Roles

[Decision 0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) amends this record: the input `comment` comes from `omnigrex_action`, which replaces `github_command`, and is the text given to the action, on GitHub or in Omnigrex.
[Decision 0109](0109-own-reviews-in-omnigrex.md) amends this record: the source `review` belongs to the core, and its trigger is `review`.

## Context
Until phase-two slice V9 a Stage's prompt named the Issue only by reference, and no Stage could receive the text of the command or the review that triggered it.
Q17 of the phase-two plan approved a fixed set of input sources, bounded, and decided on 2026-12-10 that an input may carry a prefix and be optional; Q11 gives a resume the interrupted activation's original inputs and a redirect its trigger's own.
LL5 asks that a Turn resumed from Human Handoff learn what humans wrote meanwhile, and LL2 and LL9 restore the Stage-independent guidance of `main` and make the guidance name only what the prompt renders.

## Decision
A Stage's `inputs` are sources by name or one-member objects with `prefix` and `optional`, and literals: `issue`, `change_proposal`, and `event` in the core, `comment` from `github_command` and `review` from `github_pull_request_review` registered by the GitHub provider.
The Issue body (8000 characters), the newest whole User comments that fit in 16000 characters, a command's text (4000), and a review with its inline comments (16000) are inlined as quoted, attributed reported text; a cut text names the MCP tool that reads the rest.
The Issue, its comments, and a review are read when the prompt is rendered, with the launch's credential; a command's text is frozen with the request that the command made, and a literal is in the Attempt's snapshot.
Comments of Apps and bots, Omnigrex's own included, are never inlined; a User's comment that starts with `/omnigrex` is inlined like any other User comment, as reported text that is never parsed.
`omnigrex:run` from Human Handoff gives the resumed activation the inputs that its trigger supplied, or, when it restarts a Stage whose budget refused a human trigger while nothing ran, that refused trigger's inputs, recorded with the Human Handoff; its first Turn receives the Human Handoff with the User comments written on the Issue and the current Change Proposal after the recorded handoff time, whatever its Agent Session.
A required input that a Turn would lack, whatever its source except the Change Proposal, fails the Turn's submission for good before any Runtime Process launches, and the Human Handoff's detail names the input and says that a trigger supplying it, such as a reactivating one, can restart the Stage.
Without an open Change Proposal, a resumed activation that takes `change_proposal` works on none and opens one (V5 r2 E5), and any other activation hands off with the cause `CHANGE_PROPOSAL_CHANGED`.
The Developer's and the Reviewer's built-in guidance carries the fresh mergeability check and the review rigor of LL2, and the template's `ci_fix`, `review`, and `review_fix` instructions carry the fix loop.

## Amendment (2026-12-25)
What a resumed Turn is told that humans wrote goes by the order of the conversation's entries and by what caused the Human Handoff, not by the recorded handoff time.
It is every entry of a human after that of the Human Handoff, and before it the action, the command, or the Review that caused it by exceeding the budget of its Stage, which no agent read, wherever it was given.
When the Work Item was handed off again before an agent ran, the first of these Human Handoffs and its cause count.

## Rationale
Reading at render time shows the Issue as it is when the Turn starts and stores no Issue copies in coordinator tables, while a command's text exists only in its webhook and must be frozen there.
Bounds and quoting keep human text from crowding or impersonating the prompt (Q18), and the MCP tools keep everything reachable.
Stages are repository-defined now, so guidance that holds for every Stage of a Role belongs to the Role, not to a Stage a repository may rename or drop.

## Consequences
A Stage taking `issue` costs one read of the Issue and one of its comments per Turn, a `review` input two reads, a resume one comment read per conversation, and nothing else.
A required input that a trigger cannot supply rejects the Definition in binding and `omnigrex doctor`.
Decision 0003's Stage placement of mergeability guidance is amended.

## Links
- [Phase-two plan, sections 3.6, 3.10, 3.15 LL2, LL5, LL9](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md)
- [0003: Separate personality from platform and Workflow guidance](0003-separate-personality-from-platform-and-workflow-guidance.md)
- [Stage inputs](../reference/stage-inputs.md)
