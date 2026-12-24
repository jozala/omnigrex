---
status: accepted
date: 2026-12-10
decision-makers: [Mariusz]
---
# Declare Stage outcomes through `complete_stage` with verified evidence

[Decision 0109](0109-own-reviews-in-omnigrex.md) amends this record: since milestone M8 the evidence of a review outcome is Omnigrex's own record of the Reviews of the declaring activation, and there is no review watermark.

## Context
The legacy Workflow finished each Stage through Role-specific terminal tools, such as `request_review`, whose meaning the code-defined Workflow fixed.
A configurable Workflow needs one way for any agent Stage to end with any of its named outcomes, without trusting what the agent claims.
Mariusz settled this in the phase-two design review (plan Q5, Q18, Q28), and the redaction of agent text in the legacy-loss review of 2026-12-11 (plan LL3).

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
At acceptance the summary is bounded to 4000 characters, stripped of every control character except line feeds and tabs, and stored as written, mentions and command lines included; it is never parsed as a command or trigger.
At acceptance the core also computes a redacted copy of the summary without the deployment's credentials: the model provider credentials, the subscription redactor's values, and the repository credentials of the declaring Turn (LL3).
Omnigrex stores the unredacted copy only in PostgreSQL and its backups; logs always use the redacted copy.
Every Definition action receives its action context with both copies, and an action that takes agent text uses the redacted copy unless it sets `redact: false`: an `omnigrex_event` action passes the summary to the next Stage's prompt, and a `github_comment` action with `include_agent_output` or `include_handoff_cause` appends it to its text.
An integration adapter neutralizes agent text when it publishes it: on GitHub it cannot mention people or teams, cannot form an `/omnigrex` command line, renders as quoted text, and is truncated visibly at GitHub's comment limit.
A Definition may give each outcome kind several named outcomes with their own descriptions, and the prompt lists every outcome of the Stage with its description (Q5, Q18).
An outcome with `ends_attempt: true` moves the Attempt to COMPLETED.
Outcome kinds live in a registry with one file per kind.

## Rationale
Verified evidence means that a summary can never stand in for the artifact it describes, and Role authority keeps a Developer from approving its own work.
Parsing outcomes from free text was rejected because it is unverifiable and open to prompt injection.
Stage-specific tools were rejected because tool grants come from the Role Policy and cannot vary per Stage.
Redacting the stored summary was rejected because recovery and diagnosis need what the agent wrote, and Mariusz accepts that PostgreSQL and its backups hold it; redacting only at publication was rejected because the Turn's repository credentials are known only while the Turn runs.
Redaction by default with an explicit opt-out keeps a forgotten option from publishing a credential, while a repository that needs the exact text can still ask for it.

## Consequences
A Turn that ends without an accepted declaration hands the Work Item to a human, unless [decision 0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md) retries it as an infrastructure failure.
A new outcome kind is a new registry file, and the generated schema picks it up.
Redaction removes only the secrets the deployment knows; a credential that an agent obtains elsewhere is published unless the agent leaves it out.

## Links
- [Phase-two plan, section 3.7](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#37-outcomes)
- [Phase-two plan, section 3.15](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#315-restored-legacy-behaviors) (LL3)
- [0079: Activate Stages only through explicit triggers](0079-activate-stages-only-through-explicit-triggers.md)
- [0083: Own Workflow states in the coordinator and project them on GitHub](0083-own-workflow-states-and-project-them-on-github.md)
