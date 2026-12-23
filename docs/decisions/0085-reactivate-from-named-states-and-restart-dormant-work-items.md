---
status: accepted
date: 2026-12-10
decision-makers: [Mariusz, phase-two delivery orchestrator]
---
# Reactivate from named finished states and restart dormant Work Items with any reactivating trigger

[Decision 0110](0110-run-workflows-one-after-another.md) amends this record: it lets a person start another Workflow whenever no Attempt is active; until milestone M8 delivers it, the behavior below stays.

## Context
Plan Q12 lets a trigger marked `reactivates: true` start a new Attempt at its Stage after the latest Attempt completed or moved to Human Handoff, and [decision 0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md) lets such a trigger restart a dormant Work Item whose Issue was reopened.
The legacy-equivalent template needs a push to the Change Proposal to restart CI after the Work Item completed, so that an approval never stands for a head it did not see.
[Decision 0022](0022-track-heads-without-resuming-work.md) requires that a push during a Human Handoff only tracks the head and never resumes work, which a boolean `reactivates` cannot express together with the first requirement.

## Decision
`reactivates` accepts `true`, `false`, or a non-empty list of unique finished states, `completed` and `human_handoff`; `true` names both, and `false`, the default, names neither.
Among a Definition's triggers, after the latest Attempt completed only one whose `reactivates` names `completed` starts a new Attempt, and after a Human Handoff only one that names `human_handoff`.
This decision does not limit the built-in `omnigrex:run`: it resumes the interrupted activation after a Human Handoff (Q12), and on a COMPLETED Attempt it starts a new Attempt at the Stages that `workflow.started` activates (Q28), as slice V11 of the [phase-two plan](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#310-human-interaction) implemented.
The canonical Definition snapshot writes a boolean when both or no states are named and a one-item list otherwise, so `true` and a list of both states are the same Definition and existing snapshot hashes do not change.
A dormant Work Item, whose latest Attempt the closure of its Issue cancelled, is restarted by any trigger whose `reactivates` names at least one state, beside its binding label and `omnigrex:run`.
Mariusz decided the list form; the phase-two delivery orchestrator decided the dormant restart while delivering the template.

## Rationale
The list lets the template's push trigger use `reactivates: [completed]`: a push after completion re-runs CI on the new head, while a push during a Human Handoff only moves the tracked head and `omnigrex:run` resumes the work, as decision 0022 requires.
Q12 is unchanged, because `true` keeps its meaning.
A dormant Work Item has neither a completion nor a Handoff to match, and a trigger that the Workflow marked as able to restart work is an explicit human request to start again, as decision 0077 already treats the binding label and `omnigrex:run`.

## Consequences
In decision 0077, "a `reactivates: true` trigger" restarting a dormant Work Item now reads as any trigger whose `reactivates` names a state.
In the template, a push to the open Change Proposal of a reopened Work Item restarts its CI gate.

## Links
- [Phase-two plan, section 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#310-human-interaction)
- [Resume and reactivation](../reference/repository-configuration.md#resume-and-reactivation)
- [The development Workflow template](../../.omnigrex/workflows/development.yaml)
