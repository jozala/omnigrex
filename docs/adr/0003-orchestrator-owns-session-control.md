---
status: accepted
---

# Orchestrator owns session control

In Omnigrex 2.0 (noted 2026-12-12) there are no Stage Assignments, which [decision 0082](../decisions/0082-keep-one-participant-per-workflow-and-agent-profile.md) dropped, so Control Owner is modeled independently of the activation that runs an Agent Participant.
The rule of one human-controlled Agent Session applies per platform owner, which for the configurable coordinator is the Work Item, since [decision 0084](../decisions/0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) keys the platform tables by an opaque owner instead of a Workflow.
[Decision 0084](../decisions/0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) keeps the rest of this record unchanged.

The orchestrator is the sole client and control gateway for every Agent Session, including future prompts submitted by a human UI or another agent.
Allowing clients to attach directly to a runtime would make prompt ordering, permission enforcement, cancellation, review limits, and ownership transfer vulnerable to races.

## Consequences

Stage Assignment identity and Control Owner are modeled independently, and every prompt is fenced by a transactional control revision.
A future human UI communicates with the orchestrator rather than the runtime and can acquire control only after an active Agent Turn has completed or been cancelled.
Human control is an explicit claim on one Agent Session, and at most one Agent Session in a Workflow may be human-controlled at a time.
Runtime configuration does not represent control ownership.

Agent Sessions are owned by Agent Participants as described in [ADR 0008](./0008-separate-stage-assignments-from-agent-participants.md).
