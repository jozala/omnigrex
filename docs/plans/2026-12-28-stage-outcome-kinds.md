# Correct Stage results using Workflow outcome kinds

Retained plan P1 for W-6 ([Linked Issue](https://github.com/jozala/omnigrex/issues/422)), investigated at `b5ed1bcf4664055cd2f44530a664b46a57ea7fb9`.
Mariusz confirmed the compatibility and appearance decisions in R1/A1.

## Requirements and confirmed decisions

This change fixes presentation on the Work Item page, not Workflow execution or the work performed by agents.

- An `outcome` timeline entry must expose its Workflow outcome kind separately from its freely chosen outcome name.
- When the last declared outcome is of kind `needs_human_input`, an ended Stage must show **no outcome**, unless a later declaration supplies another result.
- A declared outcome of another kind must remain the result even when a question is open and Human Handoff occurs at the same timestamp.
- Remove question-order and Human Handoff-text guessing from the calculation of Stage results.
- Cover both reported failures with regression tests.

Mariusz settled the remaining choices in **R1, answer A1**:

1. If a historical outcome's kind cannot be resolved, retain its declared name as the result, with neutral appearance; do not infer a kind from its name, nearby questions, answers, or Human Handoff text.
2. Include kind-based outcome icons and colours in this Work Item, so custom outcome names receive the appropriate appearance.

Keep the current presentation of active and waiting Stages, including pending-input continuation, unchanged.
The declaration and its report remain in the expanded history even when the ended Stage has no outcome.

## Repository findings

- `internal/coordinator/page.go` constructs the timeline and currently exposes only the outcome name.
- `repository.WorkItem` retains declarations from both activations and their waits; those declarations do not store an outcome kind.
- Each Attempt references an immutable Workflow Definition snapshot.
  Resolve a declaration through its activation, the owning Attempt, its snapshot, and that Stage's named outcome, rather than today's repository Workflow.
  This follows decision 0078 and also handles different meanings for the same Stage/outcome names across Attempts.
- `internal/ui/page.go` maps coordinator entries to REST responses; `api/openapi.yaml` is the contract and `ui/src/api/schema.d.ts` is generated from it.
- `ui/src/workItem/runs.ts` currently tracks question order and uses handoff/report comparisons to guess whether an outcome only asked a person.
- `ui/src/workItem/progress.tsx` chooses the result's appearance through the name-based mapping in `ui/src/components/OutcomeMark.tsx`.
- Existing focused tests include `internal/coordinator/page_internal_test.go`, `internal/ui/ui_test.go`, and `ui/tests/runs.test.ts`.

## Implementation approach

### 1. Enrich timeline outcomes from the owning snapshot

Add `OutcomeKind` to the coordinator timeline projection and optional JSON property `outcome_kind` to the REST timeline entry.
Its value is the Workflow outcome kind, such as `needs_human_input`, `blocked`, `change_proposal_published`, or `plan_published`; it is not the Stage kind or timeline entry kind.
Use an extensible string in the API contract, document its provenance and absence semantics, and regenerate the TypeScript schema with `cd ui && npm run generate`.

Enrich `outcome` entries by resolving their declaration's activation to its owning Attempt and Stage, restoring the Attempt's Definition through the existing snapshot repository, and looking up the declared name in that Stage's outcomes.
Reuse `Coordinator.restore` and the existing Stage-outcome lookup where practical.
Include declarations retained in waits, not just the final activation outcome.
Do not populate this field on a `stage_output` merely because that entry also names an outcome.

Read/restore each distinct required snapshot at most once per page projection, including failed lookups, rather than once per declaration.
Keep timeline ordering, timestamps, text redaction, and existing declaration content unchanged.

When historical metadata cannot identify a kind, leave `outcome_kind` absent and retain the rest of the readable timeline.
A missing/unrestorable historical snapshot, missing Stage, or missing named outcome must not trigger guessing from the current Definition.
Use existing bounded logging conventions for snapshot enrichment failures; do not expose raw stored content or secrets.
This best-effort enrichment must not change the existing error handling for reading the Work Item and its conversation, or suppress request cancellation.

No database migration or backfill is needed: the retained per-Attempt snapshots are the source of truth.
Do not add another persisted copy of outcome kinds.

### 2. Derive the Stage result directly from its declaration

In `ui/src/workItem/runs.ts`, select the last actual outcome declaration of a run and use its `outcome_kind` for interpretation.
Expose the selected result's name and kind together, or provide a shared selector, so result text and appearance cannot accidentally use different declarations.

The result rule is:

| Last declaration | Stage has ended | Displayed result |
| --- | --- | --- |
| `needs_human_input` | Yes | No outcome |
| Any other known kind | Yes | Declared name |
| Kind absent or unrecognised | Yes | Declared name, neutral appearance |
| No outcome declaration | Yes | No outcome |

A later real outcome replaces a prior `needs_human_input` declaration within the same activation.
A later `stage_output` must not become an alternative final outcome or displace the selected declaration's kind.
Do not search backwards for an older substantive outcome when the final declaration is a human-input yield.

Remove `Run.asked`, the `open`/`declaredOpen` bookkeeping, `waited`, and related result-inference branches.
Retain grouping by Attempt and Stage run, missing-start handling for historical entries, stable IDs, relocation of human causes to a newly started Attempt, and active-run detection.
Take care that run-boundary detection does not depend on a display selector that hides an ended input-yield outcome: a later activation must not be merged into that earlier run.

The existing `repeats` helper may remain solely to avoid displaying a repeated Human Handoff report twice.
It must have no influence on whether a run has an outcome.
Likewise, keep `roundOf` for current waiting/answered presentation, not historical result classification.

### 3. Style outcomes by kind, not name

Update `OutcomeMark.tsx` and `progress.tsx` to use the selected result's kind, while continuing to display the Workflow's declared name.
Use existing theme tokens and icons:

- `change_proposal_published`, `plan_published`, and `review_approved`: success appearance.
- `blocked` and `review_changes_requested`: attention appearance.
- `done`, missing/unrecognised kinds, and no result: neutral appearance.

The existing active/waiting presentation remains responsible for showing that a Stage currently needs a person.
Do not make `done` imply success: evaluated Stages use it for outcomes such as failed checks as well as passed checks or a merge.
Consequently, a familiar name such as `published`, `approved`, `passed`, or `merged` does not independently justify success styling.
No name-based fallback remains, including for historical entries.

Keep this mapping easy to unit-test under the existing Node test runner; if necessary, extract a small pure TypeScript classification helper rather than adding browser tests for mapping variants or changing the test stack.

### 4. Record the compatibility decision

During implementation, retain the plan under `docs/plans/` in accordance with repository conventions and link it from the plans index as appropriate.
Add a short decision record using the next available decision number, with Mariusz as decision maker and W-6/R1/A1 as evidence, documenting the unknown-kind fallback and why inferring historical meaning from names or question order was rejected.
Link existing snapshot and UI design decisions rather than restating them.
Do not modify `docs/plans/first-iteration.md` or add incident details to accepted specifications.

## Tests and verification

Use focused unit tests rather than introducing a new scenario, browser suite, or CI job.

### Coordinator and REST

Extend the existing page/API tests to demonstrate:

- A custom outcome name receives the kind from its own Stage and Attempt snapshot.
- Two Attempts reusing the same Stage/outcome names but different kinds retain their own meanings.
- Both wait declarations and final activation declarations are enriched.
- Unresolvable historical metadata leaves the kind absent without removing the declared name or readable timeline.
- Non-outcome entries do not gain `outcome_kind`.
- REST serialization includes the resolved field and omits an unavailable one; the regenerated client matches OpenAPI.

### UI regression coverage

Update `ui/tests/runs.test.ts` with explicit kinds and replace assertions that encoded the old heuristic.
Cover at least:

1. Human input or an answer arrives before an agent declares a custom-named `needs_human_input` outcome; cancellation or Human Handoff then ends the Stage without a later declaration: **no outcome**.
2. A question remains open while the agent declares a non-input outcome, followed by Stage end and Human Handoff at the same timestamp: retain the declared result even when the handoff does not repeat its summary.
3. An input-yield outcome followed by a substantive outcome in the same activation: display the latter.
4. A known input-yield outcome on an ended Stage is suppressed independently of answer order, handoff text, or the presence of a question entry.
5. Missing-kind historical outcomes retain their names, including a familiar name such as `needs_input`; no heuristic is applied.
6. Multiple Attempts, repeated Stage activations, missing starts, and Stage outputs still group correctly.

Add inexpensive mapping tests proving that custom names with the same kind look the same, missing/unrecognised kinds are neutral, review changes requested receives attention styling, and `done` is neutral even with a success-looking name.
Preserve existing tests for handoff text deduplication and active/waiting behavior.

Implementation verification commands:

- `mise exec -- go test ./internal/coordinator ./internal/ui`
- `cd ui && npm run check`
- `mise run check`

Run `mise run test-integration` if implementation expands into database/store behavior; the proposed projection-only approach does not require such changes.
Report actual commands/results and unavailable checks in the Change Proposal.
Planning verification was source inspection only: the workspace HEAD matched the freshly verified default-branch snapshot, and no implementation tests or code changes were made in this planning Stage.

## Acceptance criteria

- Resolvable `outcome` timeline entries include their original Workflow kind, independently of their custom names and later Definition edits.
- The two reported wrong-result cases pass explicit regression tests.
- The displayed Stage result no longer depends on question order, answer order, or handoff-summary matching.
- Unknown historical kinds preserve the declared name with neutral styling, as agreed in A1.
- Kind-based styling works for custom names without treating generic `done` as success.
- Active/waiting presentation, expanded declarations, timeline ordering, and run grouping remain intact.
- The API contract, generated client, focused tests, and normal repository gate are consistent.

## Scope boundaries

This work does not change `complete_stage` admission, waiting/continuation rules, cancellation, Human Handoff transitions, Workflow Definitions, or persisted declaration history.
It adds no external dependencies, new CI jobs, or deployment/migration requirements.
Implementation structure and small helper names are local reversible choices; the result semantics and historical fallback above are confirmed requirements.
