---
status: accepted
date: 2026-12-10
decision-makers: [Mariusz]
---
# Declare Stage outcomes through `complete_stage` with verified evidence

## Context
The legacy Workflow finished each Stage through Role-specific terminal tools, such as `request_review`, whose meaning the code-defined Workflow fixed.
A configurable Workflow needs one way for any agent Stage to end with any of its named outcomes, without trusting what the agent claims.
Mariusz settled this in the phase-two design review (plan Q5, Q18, Q28).

## Decision
An agent finishes its Stage with the generic MCP tool `complete_stage(outcome, summary)`, naming one outcome of its Stage.
Each named outcome maps to one built-in outcome kind, and Omnigrex verifies the kind's evidence before it accepts the declaration:

- `change_proposal_published`, Developer only: the associated open Change Proposal's current head is the head Omnigrex published for the declaring Turn.
- `review_approved` and `review_changes_requested`, Reviewer only: the latest native review of the associated open Change Proposal, by Reviewer authority and newer than the activation's review watermark, is in that state on the current head.
- `needs_human_input`, Developer or Reviewer: a published clarification request of the activation still waits for an answer, or human input for the Participant is pending; the activation waits instead of ending ([decision 0076](0076-continue-waiting-activations-in-the-same-session.md)).
- `blocked`, Developer or Reviewer: no artifact evidence; the Attempt moves to Human Handoff with the summary as the reason.
- `done`, Developer or Reviewer: no artifact evidence and no verified head.

A `github_checks` Stage's outcomes `passed`, `failed`, and `timed_out` are decided by the coordinator from its own reads, never by an agent.
A Definition whose Stage binds a Profile whose Role may not declare one of the Stage's outcome kinds fails to load.
At acceptance the summary is bounded to 4000 characters, stripped of control characters, and stored as written, so the next Stage's prompt receives what the agent wrote; it is never parsed as a command or trigger.
An integration adapter neutralizes the summary when it publishes it: on GitHub it cannot mention people or teams, cannot form an `/omnigrex` command line, and renders as quoted text.
A Definition may give each outcome kind several named outcomes with their own descriptions, and the prompt lists every outcome of the Stage with its description (Q5, Q18).
A `github_comment` action in an agent Stage's outcome actions may follow its template with that outcome's summary (Q14).
Slice V8 of the [phase-two plan](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#37-outcomes) implements the outcome descriptions, the control-character stripping, the adapter's neutralization, and the published summary.
An outcome with `ends_attempt: true` moves the Attempt to COMPLETED.
Outcome kinds live in a registry with one file per kind.

## Rationale
Verified evidence means that a summary can never stand in for the artifact it describes, and Role authority keeps a Developer from approving its own work.
Parsing outcomes from free text was rejected because it is unverifiable and open to prompt injection.
Stage-specific tools were rejected because tool grants come from the Role Policy and cannot vary per Stage.

## Consequences
A Turn that ends without an accepted declaration hands the Work Item to a human, unless [decision 0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md) retries it as an infrastructure failure.
A new outcome kind is a new registry file, and the generated schema picks it up.

## Links
- [Phase-two plan, section 3.7](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#37-outcomes)
- [0079: Activate Stages only through explicit triggers](0079-activate-stages-only-through-explicit-triggers.md)
