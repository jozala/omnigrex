---
status: Accepted; supersedes 0048
date: 2026-12-10
decision-makers: [Mariusz]
---
# Keep one Agent Participant per Workflow and Agent Profile

## Context
[ADR 0008](../adr/0008-separate-stage-assignments-from-agent-participants.md) separated Stage Assignments from Agent Participants and grouped both in Assignment Generations, so a new period of responsibility created new identities.
The configurable coordinator runs Stages that a repository defines, and fix Stages such as `ci_fix` and `review_fix` should continue the Developer's context.
Mariusz settled this in the phase-two design review (plan Q22).

## Decision
A Work Item's Workflow has at most one Agent Participant per Agent Profile that is not retired.
Every Stage that names the Profile, in every Attempt of the Workflow, runs that Participant and continues its Agent Session.
A Participant is created when an activation first needs its Profile, and a `github_checks` activation holds none.
Waits, continuations, and infrastructure retries run in the same Participant and Session ([decisions 0076](0076-continue-waiting-activations-in-the-same-session.md) and [0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md)).
When retention collected a Participant's retained state, the Participant is retired, and the next Attempt runs its Profile as a new Participant with a fresh Agent Session.
A new Participant is also created on an explicit runtime-binding change (Q22): when the Agent Profile's runtime binding (image, model, or environment) at the commit a new Attempt loads differs from the Participant's, that Attempt runs the Profile as a new Participant, and a running Attempt never switches runtime; slice V11 of the phase-two plan implements this.
Stage Assignments and Assignment Generations are dropped; an activation records the Participant it runs.
This supersedes the Stage Assignment and Assignment Generation parts of ADR 0008.
Its other parts stay: a Participant owns its immutable Runtime Profile binding and Agent Session lineage, Stages that select the same Profile share it, and it keeps selecting its Profile by durable name.
[ADR 0003](../adr/0003-orchestrator-owns-session-control.md) is unchanged: the orchestrator remains the only control gateway of every Agent Session.

## Rationale
A continued Session keeps the agent's context across fix loops and Attempts, as the legacy Developer kept it when it returned to its own Change Proposal.
Assignment Generations reset identities for each period of responsibility under a fixed Stage graph; with Definition snapshots and retention retirement, that epoch added mutable lifecycle without a benefit.
A Participant per Stage was rejected because it would create duplicate Sessions for one Profile, the problem ADR 0008 was written to avoid.
A new Participant per Attempt was rejected because it would lose context and repeat Session bootstrap.

## Consequences
A Participant keeps its exact Runtime Profile binding for its whole life, so a changed image, model, or environment applies from the next Attempt, through a new Participant.
Slice V11 records that replacement as a second end state besides retirement: a Participant is superseded when the Work Item is bound to another Workflow or its Profile's runtime binding changed.
The invariant is therefore at most one current Participant per Workflow and Agent Profile, one that is neither retired nor superseded.
A superseded Participant never runs again, but its Agent Session's retained state stays with the Work Item and is collected with the state of its other Participants by the Work Item's Participant retention.
The first Turn of a new Participant that continues earlier work receives the Handoff record of the interrupted Attempt, since its Session holds no memory of it.

## Links
- [Phase-two plan, section 3.12](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#312-participants-and-sessions)
- [Participant retention](../operators/retention.md)
- Supersedes [0048: Retain Participant-local Human Handoff provenance](0048-retain-participant-handoff-provenance.md) (noted 2026-12-12)
