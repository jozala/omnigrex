---
status: Accepted
date: 2026-12-28
decision-makers: [Mariusz]
---
# Display Stage results by their declared outcome kind

## Context
Workflow authors choose outcome names freely, so a name cannot identify whether a declaration only yielded for human input or supplied another result.
Question order and Human Handoff text do not reliably distinguish those cases either: an answer can arrive before the declaration, and a handoff can report an unrelated failure.
The immutable per-Attempt snapshots of [decision 0078](0078-own-workflow-definitions-in-the-repository.md) identify the original kind when historical metadata is available.
W-6's clarification R1/A1 settled how to present declarations when it is not, and whether to include kind-based appearance.

## Decision
An ended Stage has no result when its last actual declaration has kind `needs_human_input`; a later declaration replaces it.
Other declarations keep their recorded names, including when their kind is missing or unrecognised.
Unknown kinds use neutral appearance, without guessing from names, nearby questions, answers, or Human Handoff text.
The expanded history retains declarations and reports even when the result is hidden.

Outcome icons and colours follow kinds, using the existing UI design system of [decision 0118](0118-build-the-ui-from-a-design-system-on-shadcn.md).
Publication and review approval kinds use success appearance; blocked and review changes requested use attention appearance.
Generic `done` remains neutral because it also describes failed checks, while active and waiting Stages retain their own presentation.

## Rationale
Keeping an unknown declaration's name preserves recorded evidence without inventing meaning.
Showing an explicitly unknown result would hide that evidence from the Stage summary.
Keeping question-order heuristics for historical entries would preserve the ambiguity this change removes.
Name-based appearance was rejected because custom names are equally valid, and familiar success-looking names do not prove success.

## Consequences
The page projection resolves kinds best-effort from the owning snapshot, with no persisted duplicate or backfill.
Unavailable historical metadata loses semantic appearance, not readable declarations.

## Links
- W-6 / R1 / A1, Mariusz's confirmed answers in the [Linked Issue conversation](https://github.com/jozala/omnigrex/issues/422).
- [Retained implementation plan P1](../plans/2026-12-28-stage-outcome-kinds.md).
