# Human handoffs

[User guide](README.md) · [Documentation hub](../README.md)

A Human Handoff means that the work stopped and a person has to remove a cause.
It is not a [question](clarification.md): an agent that only waits for your answer goes on by itself when it has it.

The state of the Work Item is **Human Handoff**, and the inbox lists it.
With a Linked Issue, the shipped Workflows also show `omnigrex:needs-human` there, and Omnigrex explains the cause in a comment.

## Read the cause

Open the Work Item: under **What you can do** you find why it stopped, in one sentence, and the details, such as the agent's own reason.
Treat an agent's reason as a claim to check, not as proof that nothing else failed.

| Cause | What it means |
| --- | --- |
| The agent is blocked | It needs a decision or something that it cannot get itself |
| A Stage used up its budget | Repairs or changes did not lead to the result in the number of tries that the Workflow allows |
| The agent's Turn failed, or ended without an outcome | A technical problem, or the agent could not say how its Stage ended |
| An action failed | GitHub refused something for good, or was away for too long |
| The checks timed out or could not be read | See [CI gate handoffs](#ci-gate-handoffs) |
| A merge or publish Stage could not finish | See [Merge handoffs](#merge-handoffs) and [Publish handoffs](#publish-handoffs) |
| The Pull Request was closed or changed | Somebody acted on it while the Workflow worked with it |

The operator also finds the cause in the log; see [application observability](../observability/application.md).

## Resume the work

1. Remove the cause.
   When you do not know how, [find the responsible person](#find-the-responsible-person).
   A change of the repository's configuration has to be on the default branch.
2. Write what the agent should know into **Note for the agent**.
3. Choose **Resume**.

On GitHub, write the note as a comment on the Issue, and then add the label `omnigrex:run` to the Issue or to the Work Item's Pull Request.
You need write permission in the repository for that.
Omnigrex removes the label, and comments when nothing could start.

Resuming starts a new Attempt with fresh budgets, on the Workflow Definition that is on the default branch now.
It restarts the Stage that stopped, in the same Agent Session.
The agent learns why the work stopped, and reads your note and what people wrote on the Work Item since then.
When the restarted Stage runs no agent, such as the one that waits for the checks, the next agent learns it.

Nothing else resumes the work: not a comment, an answer, a push, or checks that pass, unless the Workflow says so with [`reactivates`](../reference/repository-configuration.md#workflow-triggers).
You can start [another Workflow](workflow-and-labels.md#start-work-again) instead, or close the Work Item.

### When you cannot resume

- **An agent is still stopping.** Try again a little later.
- **The Pull Request was merged.** Create a new Work Item for further work.
- **The Work Item is closed.** Reopen it first.
- **The Stage needs an open Pull Request.** A review cannot go on without one: reopen the Pull Request.
- **The Stage needs a text** that nobody gave it, for example after the Workflow changed: use the action that takes the text.

When you closed the Pull Request without merging it and a Developer Stage resumes, the Developer opens a new one from the same branch, `omnigrex/w-<n>`.
Delete the branch first if the work should start from the default branch.

## Find the responsible person

| Reported condition | Who can usually resolve it |
| --- | --- |
| Ambiguous acceptance criteria or an unresolved product choice | Work Item author or project maintainer |
| Review or CI-repair budget exhausted, incomplete CI evidence at deadline, or a Change Proposal requiring human judgment | Project maintainer |
| Invalid Agent Profile, missing skill, or unsupported repository environment | [Repository owner](../repository-owners/troubleshooting.md) |
| Provider access, GitHub App permissions, missing images, storage, or runtime failure | [Operator](../operators/troubleshooting.md) |
| A merge Stage refused by branch protection or a ruleset, such as a missing approvals bypass of the Developer App | [Repository owner](../reference/repository-configuration.md#merge-stage-github_merge-stages) |
| A merge Stage whose comparison or branch policy read GitHub denied the Developer App, such as for a missing Contents or Administration read permission | [Operator](../operators/github-apps.md) |
| A merge Stage whose comparison or branch policy read GitHub answered with HTTP 404, finding no such base branch or comparison | [Repository owner](../reference/repository-configuration.md#merge-stage-github_merge-stages) |
| A merge Stage whose pull request moved or was closed after the review | Project maintainer |
| A publish Stage refused by branch protection or a ruleset, or one whose path or message does not fit the Work Item | [Repository owner](../reference/repository-configuration.md#publish-stage-repository_publish-stages) |
| A publish Stage whose Work Item holds no plan to publish yet | Project maintainer, who runs the Planner Stage first |
| A publish Stage whose branch, commit, Side Pull Request, or merge GitHub denied the Developer App with HTTP 403, such as for a missing Contents or Pull requests write permission | [Operator](../operators/github-apps.md) |
| A publish Stage whose Side Pull Request failed its checks, conflicts, is behind the default branch, or was changed or closed by someone else | Project maintainer |
| A publish Stage whose linking comment GitHub refused, such as on a locked Issue, or whose branch another branch's name blocks | Project maintainer, who unlocks the Issue or renames or deletes the blocking branch |

## What to include when asking for help

Name the Work Item, its Pull Request with the current commit, the cause, and what changed since the handoff.
Keep keys, prompts, and private repository content out of public reports.

## CI gate handoffs

A CI gate deadline means the selected checks had not all finished, or could not be read, not that the code failed.
Check the checks of the Pull Request's head and the repository's required checks; repair CI registration or access before you resume.
A budget handoff after CI repairs means the Developer repaired failing checks as often as the Workflow allows in one Attempt.
Inspect the failures before deciding whether to repair manually or resume with a fresh budget.
Late CI completion alone does not resume the work.

## Merge handoffs

A merge Stage merges only the head that the Reviewer approved, so it hands off rather than merge anything else.
`MERGE_REFUSED` quotes why: no approval to merge, GitHub's message when it refused the merge or denied the Developer App permission, GitHub's answer when it refused the comparison of the base branch with the approved head or the read of the base branch's policy, or a Work Item whose Issue or pull request reference Omnigrex cannot read, which the operator should investigate.
When GitHub refused the merge itself on a default branch that requires approving reviews, the usual fix is the Developer App's approvals bypass that the [Merge Stage reference](../reference/repository-configuration.md#merge-stage-github_merge-stages) describes, which doctor also reports when it is missing; the repository owner sets it up.
The Stage compares the base branch with the approved head, and reads the base branch's classic protection and rulesets when the head is behind, to tell whether the base requires up-to-date branches.
When GitHub denied one of those reads, such as with HTTP 403 for a missing Contents read or Administration read permission of the Developer App, the operator restores the permission that the [GitHub App setup](../operators/github-apps.md) lists.
When it answered HTTP 404, GitHub found no such base branch or no such comparison, and the detail quotes GitHub's message; the repository owner checks the base branch and restores it if it was deleted.
After the fix, resuming restarts the merge Stage, which merges the approved head without another review.
`CHANGE_PROPOSAL_CHANGED` means the pull request was closed, replaced, or retargeted, or that its head moved since the approval, so a new review must approve the new head before anything merges.
Resuming alone restarts the merge Stage, which hands off again; instead use a trigger that reactivates the Reviewer Stage from `human_handoff`, such as an action for a new review that the Workflow declares, so the new head is reviewed and then merged.
A closed pull request must be reopened before anything merges.
A pull request that somebody merged at another head closes the Work Item instead; only a Workflow with `close_on_merge: false` hands off then, and further work needs a new Work Item.
`MERGE_TIMED_OUT` means GitHub did not report whether the pull request can merge before the Stage's deadline, or a GitHub read or the merge call kept failing; check the pull request on GitHub, then resume.
Its detail may also name a read that GitHub refused, such as a denied branch policy read, which is fixed as for `MERGE_REFUSED` before you resume.
A merge that conflicts with the base branch is no handoff: the Workflow decides what follows, such as a Developer Stage that resolves the conflicts.

## Publish handoffs

A publish Stage writes a plan that Omnigrex holds into the repository through a Side Pull Request, which is never the Work Item's Change Proposal, and hands off rather than write or merge anything else.
`PUBLISH_REFUSED` quotes why: the Work Item holds no plan to publish yet, a placeholder of the Stage's path or message has no value for this Work Item, GitHub refused the branch, the commit, the Side Pull Request, the comment that links it on the Issue, such as on a locked or deleted Issue, or the merge, with GitHub's answer, another branch's name, such as `omnigrex/publish` or `omnigrex/publish/w-<n>`, blocks the Stage's branch, another pull request uses the Stage's branch, a required check failed, the Side Pull Request conflicts with the default branch or is behind one that requires up-to-date branches, the open Side Pull Request is at a commit that the Stage did not record, someone pushed to the Stage's branch while it wrote the plan, or someone else closed it, merged it at another head, retargeted it, or pushed to it before the Stage published the plan through it, with or without `merge`.
A missing plan needs a Planner Stage to publish one first; a path or message that does not fit needs the repository owner to change the [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages).
A branch that blocks the Stage's branch needs to be renamed or deleted before you resume.
When GitHub refused the merge on a default branch that requires approving reviews, the usual fix is the same approvals bypass as for a merge Stage.
A refusal that is not temporary, such as a ruleset's or push protection's, hands off at once with GitHub's answer; fix the policy, the plan, or the Stage's path and resume.
The Stage records each commit before the branch points at it, and builds on and merges only recorded heads, so it never merges a fix pushed to the Side Pull Request, even one that holds exactly the plan with the Stage's commit message.
For a failed check that a rerun passes, rerun it and resume.
For anything else, such as a conflict, an out-of-date branch, or a commit someone else pushed, either close the Side Pull Request and resume, which deletes its branch with every commit on it and publishes the plan anew from the default branch's head, or review and merge the Side Pull Request yourself and then resume.
That resume ends the Stage with `published` only when what you merged holds the plan unchanged; otherwise it publishes the stored plan anew in a new Side Pull Request, which replaces your change of the plan's file once it merges.
To change the plan itself, replan instead, so the Planner declares a new revision that the Stage then publishes.
A merge at the head the Stage pushed, yours included, ends the Stage with `published` on its own only while the Stage still waits to merge; after a handoff, it takes the resume.
`PUBLISH_TIMED_OUT` means the required checks did not pass, GitHub did not report whether the Side Pull Request can merge, GitHub kept reporting the head the Stage wrote onto, the Stage created its commit but did not point the branch at it, or a GitHub read or write kept failing before the Stage's deadline; check the Side Pull Request on GitHub, then resume.
After the fix, resuming restarts the publish Stage, which adds a commit to the Side Pull Request while it is open and holds only what the Stage pushed, opens a new one when it was merged or closed, and publishes nothing again when the default branch already holds the plan.

## When Omnigrex says that it keeps retrying

A message of Omnigrex in the timeline, and on the Issue if there is one, can say that some of its work failed repeatedly and that it keeps retrying, such as stopping an interrupted agent.
That is not a Human Handoff: the work goes on by itself once a retry succeeds, and resuming does not help.
Ask the operator to look for the failure in the log.

Next: [Repository troubleshooting](../repository-owners/troubleshooting.md) or [operator troubleshooting](../operators/troubleshooting.md).
