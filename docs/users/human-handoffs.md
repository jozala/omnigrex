# Resolve a Human Handoff

[User guide](README.md) · [Documentation hub](../README.md)

> **Legacy Workflow.** Apart from [Resume in the configurable coordinator](#resume-in-the-configurable-coordinator), this guide describes the legacy code-defined Workflow, which this revision does not provide.
> See the [current status](../README.md#current-status).

## Resume in the configurable coordinator

A Work Item in Human Handoff has the label `omnigrex:human-handoff`, or the one the repository's [GitHub settings](../reference/repository-configuration.md#github-settings) name, and runs no Stage.
After you resolved the cause, add `omnigrex:run` to the Issue; you need at least repository write permission.
Omnigrex removes `omnigrex:run` and starts a new Attempt on the Workflow Definition currently on the default branch, with fresh budgets, so a corrected Definition takes effect.
The new Attempt restarts the Stage that reported it was blocked, or that was running or queued when the work stopped, or the Stage whose budget ran out, and continues its agent's Agent Session.
A restarted CI gate evaluates the checks of the pull request's current head anew.
A handoff stops the Turn that is running; until it has finished, Omnigrex removes `omnigrex:run` with a comment asking you to add it again.
If the pull request was merged, `omnigrex:run` starts nothing and the comment asks for a new Issue; the same holds for a merged pull request that the agent opened but never reported, and for a reactivating label, command, review, or push after the Work Item completed.
If you closed the pull request without merging it, the new Attempt opens a new one from the same branch `omnigrex/issue-<number>`: the agent starts from the branch as the closed pull request left it, is told that pull request was closed, and can revert what should not be kept.
Delete the branch first if the new work should start from the default branch.
A reactivating review or push on a closed pull request starts nothing; Omnigrex says so in one comment for its pushes and one for its reviews per Attempt, however many arrive, and you reopen the pull request to work on it again.
A Stage that only reviews the pull request cannot resume without an open one: reopen the pull request first, or the comment explains that no Change Proposal is open.
If retention already deleted that Session, a new agent identity with a fresh Session receives the Handoff explanation instead.
After you closed and reopened the Issue, `omnigrex:run` resumes a Work Item in Human Handoff in the same way, and restarts one whose Attempt the closure cancelled with the Stage of `workflow.started`; see [Close and reopen an Issue](workflow-and-labels.md#close-and-reopen-an-issue).
While the Issue is closed, `omnigrex:run` is removed with a comment that says the Issue is closed.
The new Attempt does not accept answers to the questions of earlier Attempts, and an answer to them that no agent received yet is not delivered to it.
`omnigrex:run` on any other Work Item that is not in Human Handoff is removed and does nothing.
Labels, `/omnigrex` commands, reviews, and pushes that the Workflow subscribes to start nothing after a handoff unless the Workflow lets them reactivate from `human_handoff`, with `reactivates: true` or `reactivates: [human_handoff]`; see [Workflow triggers](../reference/repository-configuration.md#workflow-triggers).
A push that starts nothing still moves the pull request's head, and `omnigrex:run` resumes the work on that head.
In the [development Workflow](../repository-owners/development-workflow.md), a push reactivates only a completed Work Item, so a push during a handoff waits for `omnigrex:run`.

For ordinary agent questions, use [clarification](clarification.md), which preserves the current Workflow Attempt without `omnigrex:run`.
A Human Handoff means autonomous progress has stopped and a person must resolve the reported condition.
Start with the `omnigrex:needs-human` explanation on the Issue rather than repeatedly adding the command label.

## Read the explanation

The main comment leads with the stopping condition, proposed human intervention, and supported continuation.
When available, agent-reported explanation, observations, completed work and material uncertainty are labeled separately.
Required actions and risks stay visible; supporting evidence and technical diagnostics are expandable.
Reported diagnoses are not independent proof that other failures cannot exist.
The Orchestrator supplies the Work Item/current Change Proposal association and tracked head.
When the tracked head has moved, the source observation head remains separate: earlier test claims do not qualify the newer revision.

Older persisted handoffs and infrastructure/budget failures may have no contextual report.
Their comments use the known stopping condition and troubleshooting guides without inventing an owner, completed work or root cause.
A bounded legacy diagnostic excerpt is explicitly labeled when the entire diagnostic cannot be published.
Operational safety reports do not establish that a Workflow is stopped or eligible for reactivation; follow the linked operator procedure instead.

## Find the responsible person

| Reported condition | Who can usually resolve it |
| --- | --- |
| Ambiguous acceptance criteria or an unresolved product choice | Work Item author or project maintainer |
| Review or CI-repair budget exhausted, incomplete CI evidence at deadline, or a Change Proposal requiring human judgment | Project maintainer |
| Invalid Agent Profile, missing skill, or unsupported repository environment | [Repository owner](../repository-owners/troubleshooting.md) |
| Provider access, GitHub App permissions, missing images, storage, or runtime failure | [Operator](../operators/troubleshooting.md) |

## Reactivate after resolving the cause

1. Read the diagnostic and correct the reported prerequisite or ambiguity.
2. If repository configuration changed, publish it to the default branch and ensure required skills are also present in the Change Proposal checkout.
3. Ask the operator to rerun preflight when installation prerequisites or repository configuration were involved.
4. Confirm that the Issue is open.
5. Add `omnigrex:run` again to the Issue or current Change Proposal.

This creates a fresh Workflow Attempt and resets retry, review, and CI-repair budgets without erasing history.
Successful CI, comments and pushes alone do not reactivate a handed-off Workflow.
Do not edit state labels to simulate progress.

## When publication succeeded but verification did not

Omnigrex distinguishes a successful GitHub mutation from acceptance of its Workflow outcome.
If review submission or a Developer handoff succeeded but verification could not complete, the diagnostic explains that distinction.
During the verification window, Omnigrex retries reads without prompting the agent or repeating the mutation.

After the resulting Human Handoff, an explicit `omnigrex:run` can first revalidate the recorded intent when the Stage, Role, Assignment Generation, and automation-controlled Session still match.
Otherwise normal reactivation applies.
A remembered conversation or final model response alone is not proof of a successful terminal intent.
Let Omnigrex reconcile its own recorded operations rather than manually recreating reviews or publications.

## What to include when asking for help

Share the Issue and Pull Request, relevant head SHA, diagnostic category, and what changed since the handoff.
An operator can correlate safe identifiers with deployment logs.
Keep provider keys, private keys, raw prompts, and private repository content out of public reports.

Next: [Repository troubleshooting](../repository-owners/troubleshooting.md) or [operator troubleshooting](../operators/troubleshooting.md).

## CI admission handoffs

A waiting deadline means required evidence is missing, pending, or unavailable, not that the code failed.
Check the selected contexts, head, deadline, and permission diagnostics in the progress comment; repair CI registration or access before reactivation.
A repair-budget handoff means three automatic returns to the Developer have occurred since the last fully successful selected-CI admission.
Inspect the reported failures and scoped diagnostics before deciding whether to repair manually or explicitly start another Attempt.
Late CI completion alone cannot resume either handoff.
