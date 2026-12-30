---
status: Accepted; amended by 0092, 0093, and 0109; later changes noted in the record
date: 2026-12-10
decision-makers: [Mariusz]
---
# Declare Stage outcomes through `complete_stage` with verified evidence

[Decision 0109](0109-own-reviews-in-omnigrex.md) amends this record: since milestone M8 the evidence of a review outcome is Omnigrex's own record of the Reviews of the declaring activation, and there is no review watermark.
The amendment of 2026-12-27 below extends the evidence of `change_proposal_published` to an unreported head that an earlier Turn published.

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

## Amendment (2026-12-27)
The evidence of `change_proposal_published` also holds without a publication of the declaring Turn, when the associated or bound Change Proposal is open, Omnigrex published its current head for the same Work Item earlier, and no accepted outcome of that kind has reported that head yet.
What the declaring Turn published counts as before, and so does a Pull Request that it opened, at whatever head the branch has.
A Developer opens another one only after a person closed or merged the last one, so this exception to the points below stays.

- The published heads are those of the recorded publications (`publish_changes`) of all Turns of the Work Item that moved the branch, including one whose outcome was unknown until recovery found it on the branch.
- A head that a person pushed is no published head, and neither is a published head that the Change Proposal has left.
- A head is reported by an accepted outcome of any Attempt and Stage, whose kind is that of the Definition which that Attempt runs.
  A verdict of the same head reports no publication.
- After a request for changes or failed checks the Developer therefore still has to publish something new when the judged head was reported, as it is in every Workflow that reviews or checks what an outcome published.
- A Turn that a retry repeats after an infrastructure failure works on the Change Proposal of its first submission, so a first Turn that was lost after it opened the Pull Request can still end in a Human Handoff, which a resume now leaves.

Before this, an instruction or an answer that arrived after a publication and needed no change ended in a Human Handoff that no resume could leave: the next Turn had nothing to publish, and its declaration was refused.
Mariusz decided this on 2026-12-27.
Counting any head that Omnigrex published was rejected, because an agent could then answer a request for changes by declaring the same head again.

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
