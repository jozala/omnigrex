---
status: Accepted; extends 0083; later changes noted in the record
date: 2026-12-15
decision-makers: [Mariusz]
---
# Let a provider action kind own its options and know its try

## Context
Decision 0083 gave a provider's action kinds a value and, through the context form, the options `text` and `include_agent_output`, and decision 0080 (LL3) added `include_handoff_cause` and `redact`; the core records them with each effect and passes them to the provider.
`github_issue_create` (M6-Q10, decision 0093) also needs a title prefix and labels, which mean nothing to the core, and it publishes only the agent's output, so its `text` must be optional, as slice P4 made it for `github_issue_description_update` with the context form's `TextOptional`.
Its effect must create one Issue across retries without reading every Issue of a busy repository on each try, so the provider needs to know whether an earlier try can have run and since when.
The core stays provider-neutral (decision 0087).

## Decision
`github_issue_create` makes `text` optional through the same `TextOptional`, so an action of either kind without text must append something.
An action kind's context form may declare members of its own, each with its JSON Schema; the Definition records them as the action's options, a canonical JSON object that the core stores with the effect, never reads, and passes to the provider unchanged.
Every effect records when its first try was claimed, and every action request carries its try number, counted from 1, and that time.
Since each claim is recorded before its try runs, a try number of 1 means that no earlier try ran.

## Rationale
Provider members keep GitHub's vocabulary out of the core, which a core field per option, such as labels, would not.
Encoding the options into the action's value would overload a field that the core and validation read as text.
Reading the provider's state from the Definition snapshot at run time would tie a running effect to a later Definition.
The try number and first try time let a provider skip a recovery lookup on the first try and bound it on a retry, instead of scanning history on every try within the effect's lease.

## Consequences
The effect queue gains two columns, the options and the first try, in a forward migration.
A provider that needs more configuration of an action adds members without changing the core.
`github_issue_description_update` and `github_issue_create` share one mechanism for optional text, the context form's `TextOptional`, with one rule that an action must write something.
This qualifies decision 0093's idempotent creation across retries: a lost response creates no second Issue, but deleting or transferring the created Issue, or removing its marker, before a retry can lead to a second one, and so can a coordinator clock more than an hour ahead of GitHub's, since a retry looks back only to the first try less one hour.

## Amendment (2026-12-24)
`work_item_create` and `work_item_description_update`, which replace the two actions named here, are kinds of the core, so the core reads the title prefix and the labels itself ([decision 0106](0106-own-work-items-in-omnigrex.md)).
A provider's action kinds keep their own options as decided.
No action creates an Issue any more, so an effect no longer records when it was first tried, and a request no longer carries its try.
Mirroring looks for an Issue whose creation response was lost among those created since the Issue was asked for, less one hour, and the consequences named here for a deleted Issue, a removed marker, and a clock ahead of GitHub's stay.

## Links
- [M6 plan](../plans/omnigrex-2.0-m6-planner.md), section 3.4 and slice P5.
- [0080: Declare Stage outcomes through `complete_stage` with verified evidence](0080-declare-stage-outcomes-with-verified-evidence.md).
- [0083: Own Workflow states and project them on GitHub](0083-own-workflow-states-and-project-them-on-github.md).
- [0087: Keep the coordinator core behind a neutral provider boundary](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md).
- [0093: Show a Stage output on GitHub through Definition actions](0093-show-a-stage-output-on-github-through-definition-actions.md).
