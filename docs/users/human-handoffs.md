# Resolve a Human Handoff

[User guide](README.md) · [Documentation hub](../README.md)

## Resume in the configurable coordinator

A Work Item in Human Handoff has the label that its Workflow Definition declares as its `human_handoff` [state indicator](../reference/repository-configuration.md#state-indicators), such as `omnigrex:needs-human` in the development Workflow, if it declares one, and runs no Stage.
After you resolved the cause, add `omnigrex:run` to the Issue or to the Work Item's pull request; you need at least repository write permission.
You can also use Resume on the Work Item's page in [Omnigrex itself](../reference/repository-configuration.md#acting-in-omnigrex-itself), beside why the work stopped, with a note that the agent reads.
On the pull request it works exactly as on the Issue: Omnigrex removes it from the pull request and posts any explanation on the Issue.
Only the Work Item's current pull request counts: the one the Workflow recorded, or else the one open pull request that the Developer opened from the Work Item's branch `omnigrex/w-<n>`; `omnigrex:run` on any other pull request does nothing.
Omnigrex removes `omnigrex:run` and starts a new Attempt on the Workflow Definition currently on the default branch, with fresh budgets, so a corrected Definition takes effect.
The new Attempt restarts the Stage that reported it was blocked, or that was running or queued when the work stopped, or the Stage whose budget ran out, and continues its agent's Agent Session.
The restarted Stage keeps what its trigger supplied, such as the text of the command that started it, or of the command whose Stage budget ran out, and its agent is told why the work stopped and receives the comments and reviews that people wrote on the Issue and on the pull request after the handoff, so write what the agent should know there before you add `omnigrex:run`.
If the restarted Stage now needs something its trigger never supplied, such as a command's text after the Workflow changed, no agent starts and the work returns to Human Handoff, whose detail names the missing input; start the Stage with a trigger that supplies it, such as a command that reactivates it.
A restarted CI gate evaluates the checks of the pull request's current head anew.
No agent runs in a restarted CI gate, merge Stage, or publish Stage, so the next agent that runs is told why the work stopped and receives those comments and reviews.
A restarted merge Stage merges the head that the Reviewer approved, even when the approval came in an earlier Attempt, as long as the Reviewer requested no changes since; see [Merge handoffs](#merge-handoffs).
A handoff stops the Turn that is running; until it has finished, Omnigrex removes `omnigrex:run` with a comment asking you to add it again.
If the pull request was merged, `omnigrex:run` starts nothing and the comment asks for a new Issue; the same holds for a merged pull request that the agent opened but never reported, and for a reactivating label, command, review, or push after the Work Item completed.
If you closed the pull request without merging it, the new Attempt opens a new one from the same branch `omnigrex/w-<n>`: the agent starts from the branch as the closed pull request left it, is told that pull request was closed, and can revert what should not be kept.
Delete the branch first if the new work should start from the default branch.
A reactivating review, push, label, or command on a closed pull request starts nothing; Omnigrex says so in one comment per kind per Attempt, however many arrive, removes such a label from the pull request, and you reopen the pull request to work on it again.
A Stage that only reviews the pull request cannot resume without an open one: reopen the pull request first, or the comment explains that no Change Proposal is open.
If retention already deleted that Session, a new agent identity with a fresh Session receives the Handoff explanation instead.
After you closed and reopened the Issue, `omnigrex:run` resumes a Work Item in Human Handoff in the same way, and restarts one whose Attempt the closure cancelled with the Stage of `workflow.started`; see [Close and reopen an Issue](workflow-and-labels.md#close-and-reopen-an-issue).
While the Issue is closed, `omnigrex:run` is removed with a comment that says the Issue is closed.
The new Attempt does not accept answers to the questions of earlier Attempts, and an answer to them that no agent received yet is not delivered to it.
After the Work Item completed, `omnigrex:run` starts a new Attempt with the Stage of `workflow.started`; see [Start or resume work](workflow-and-labels.md#start-or-resume-work).
`omnigrex:run` on a Work Item whose Attempt is still running is removed and does nothing.
Trigger labels, the commands of declared actions, reviews, and pushes start nothing after a handoff, without a comment, unless the Workflow lets them reactivate from `human_handoff`, with `reactivates: true` or `reactivates: [human_handoff]`; see [Workflow triggers](../reference/repository-configuration.md#workflow-triggers).
A push that starts nothing still moves the pull request's head, and `omnigrex:run` resumes the work on that head.
In the [development Workflow](../repository-owners/development-workflow.md), a push reactivates only a completed Work Item, so a push during a handoff waits for `omnigrex:run`.

## Safety reports

Some platform work of an Agent Turn must finish before the Workflow can go on: applying the Turn's result, stopping the runtime of an interrupted Turn, and checking which GitHub changes an interrupted Turn made.
When that work keeps failing, Omnigrex comments once on the Issue that it repeatedly failed and keeps retrying, at least every 15 minutes.
A safety report is not a Human Handoff: the Attempt keeps its state and labels, and the Workflow goes on by itself once a retry succeeds.
Ask the operator to check the Omnigrex logs for the failure; adding `omnigrex:run` does not help while the Attempt is running.
Closing the Issue while such work is pending reports nothing.

For ordinary agent questions, use [clarification](clarification.md), which keeps the current Workflow Attempt without `omnigrex:run`.
A Human Handoff means autonomous progress has stopped and a person must resolve the reported condition.
In the [development Workflow](../repository-owners/development-workflow.md) the Issue shows `omnigrex:needs-human` and gets a notice from Omnigrex.

## Read the explanation

The notice says how to resume, the same in every Workflow.
It then explains the cause in one sentence and quotes the detail, such as the Stage whose budget was used up or the action that failed, and for a declared `blocked` outcome it quotes the agent's reason.
A Workflow can post a comment of its own beside the notice with its `on_handoff` hook.
When GitHub does not take the notice, the `omnigrex:needs-human` label and the Work Item's record still show the Human Handoff; see [mirroring to the Linked Issue](../reference/repository-configuration.md#mirroring-to-the-linked-issue).
The operator also finds the cause in the orchestrator log `a Work Item moved to Human Handoff` and in the Work Item's ledger; see [application observability](../observability/application.md).
The causes are an exhausted Stage budget, a declared `blocked` outcome with the agent's reason, a Turn that ended without an outcome or failed, an action that failed for good, a CI gate that timed out or could not read its checks, a merge Stage that could not merge or timed out, a publish Stage that could not publish or merge its plan or timed out, and a Pull Request that was closed or changed under the Workflow, or merged while the Workflow has [`close_on_merge: false`](../reference/repository-configuration.md#closing-after-a-merge).
Treat an agent's reason as a claim to check, not as proof that nothing else failed.
Quoted agent text never mentions anyone or forms an `/omnigrex` command.
When the `blocked` outcome carried a [Stage output](../reference/repository-configuration.md#outcome-guidance-and-published-output), the notice still quotes the reason in the detail and also shows the output after it, as Markdown, where only mentions of the Issue's human participants stay live and no line forms an `/omnigrex` command.
An output that does not fit in the notice is left out, and the notice says so; Omnigrex keeps it, so ask the operator for it when the reason does not tell enough.
Omnigrex replaces the deployment's credentials in the notice with `[REDACTED]`.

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

## Reactivate after resolving the cause

1. Find the cause and correct the reported prerequisite or ambiguity.
2. If repository configuration changed, publish it to the default branch and ensure required skills are also present in the Change Proposal checkout.
3. Ask the operator to rerun preflight when installation prerequisites or repository configuration were involved.
4. Confirm that the Issue is open.
5. Add `omnigrex:run` to the Issue, as [Resume in the configurable coordinator](#resume-in-the-configurable-coordinator) describes.

This starts a fresh Workflow Attempt with fresh budgets without erasing history.
Successful CI, comments, and pushes alone do not reactivate a handed-off Workflow unless the Workflow lets a trigger reactivate from `human_handoff`.
Do not edit state labels to simulate progress.

## What to include when asking for help

Share the Issue and Pull Request, relevant head SHA, diagnostic category, and what changed since the handoff.
An operator can correlate safe identifiers with deployment logs.
Keep provider keys, private keys, raw prompts, and private repository content out of public reports.

Next: [Repository troubleshooting](../repository-owners/troubleshooting.md) or [operator troubleshooting](../operators/troubleshooting.md).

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
After the fix, `omnigrex:run` restarts the merge Stage, which merges the approved head without another review.
`CHANGE_PROPOSAL_CHANGED` means the pull request was closed, replaced, or retargeted, or that its head moved since the approval, so a new review must approve the new head before anything merges.
`omnigrex:run` alone restarts the merge Stage, which hands off again; instead use a trigger that reactivates the Reviewer Stage from `human_handoff`, such as an action for a new review that the Workflow declares, so the new head is reviewed and then merged.
A closed pull request must be reopened before anything merges.
A pull request that somebody merged at another head closes the Work Item instead; only a Workflow with `close_on_merge: false` hands off then, and further work needs a new Issue.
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
After the fix, `omnigrex:run` on the Issue restarts the publish Stage, which adds a commit to the Side Pull Request while it is open and holds only what the Stage pushed, opens a new one when it was merged or closed, and publishes nothing again when the default branch already holds the plan.
