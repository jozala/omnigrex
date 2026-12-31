# Human handoffs

[User guide](README.md) · [Documentation hub](../README.md)

A Human Handoff means that the work stopped and a person has to remove a cause.
It is not a [question](clarification.md): an agent that only waits for your answer goes on by itself when it has it.

The state of the Work Item is **Human Handoff**, and Home lists it under **Needs you**.
With a Linked Issue, the shipped Workflows also show `omnigrex:needs-human` there, and Omnigrex explains the cause in a comment.

## Read the cause

Open the Work Item: under **Resume the work** you find why it stopped, in one sentence, and the details, such as the agent's own reason.
After the Pull Request was merged, nothing resumes the work any more, and the cause stands in the **Timeline** alone.
Treat an agent's reason as a claim to check, not as proof that nothing else failed.

| What the page says | Cause in the log | What to do |
| --- | --- | --- |
| The agent is blocked and needs a person. | `BLOCKED` | Decide or provide what the agent names, and write it into the note |
| A Stage ran as often as its limit allows. | `LIMIT_EXHAUSTED` | Look at what the repairs or reviews did not solve, then resume with a fresh budget or repair it yourself |
| The agent used up its steps before it declared an outcome. | `STEP_BUDGET_EXHAUSTED` | Resume; when it happens again, make the task smaller or ask the repository owner for a higher [step budget](../reference/agent-step-budgets.md) |
| The agent ended its work without declaring an outcome. | `NO_OUTCOME` | Read the agent's last messages, and resume with a note |
| The prompt of the agent failed or reached a limit. | `PROMPT_FAILED` | The details name the failure; the operator checks the model provider |
| The run of the agent failed. | `TURN_FAILED` | Ask the operator; the details tell what failed |
| Omnigrex cannot tell which changes of the agent took effect. | `MUTATIONS_UNRECONCILED` | Compare the Pull Request and the Issue with what the agent said that it did, and ask the operator |
| An action of the Workflow failed for good. | `EFFECT_FAILED` | The details name the action and GitHub's answer, or the text that a Stage lacks |
| The checks did not finish in time. | `CHECKS_TIMED_OUT` | See [CI gate handoffs](#ci-gate-handoffs) |
| Omnigrex cannot read the checks. | `CHECKS_UNREADABLE` | Ask the operator |
| The Change Proposal was changed, closed, or merged meanwhile. | `CHANGE_PROPOSAL_CHANGED` | Reopen a closed Pull Request, and resume; for a merge Stage, see [Merge handoffs](#merge-handoffs) |
| The Change Proposal cannot be merged. | `MERGE_REFUSED` | See [Merge handoffs](#merge-handoffs) |
| The Change Proposal could not be merged in time. | `MERGE_TIMED_OUT` | See [Merge handoffs](#merge-handoffs) |
| The plan cannot be published. | `PUBLISH_REFUSED` | See [Publish handoffs](#publish-handoffs) |
| The plan could not be published in time. | `PUBLISH_TIMED_OUT` | See [Publish handoffs](#publish-handoffs) |

The operator also finds the cause in the log; see [log events](../reference/log-events.md#human-handoffs).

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

Nothing else resumes the work: not a comment, an answer, a push, or checks that pass, unless the Workflow says so with [`reactivates`](../reference/workflow-triggers.md).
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

| What is wrong | Who can usually resolve it |
| --- | --- |
| Unclear acceptance criteria, or an open product choice | The author of the Work Item, or a project maintainer |
| A used-up budget, checks that did not finish, or a change that needs a person's judgment | A project maintainer |
| An invalid Agent Profile or Workflow, a missing skill, the development environment, branch protection, or a ruleset | The [repository owner](../repository-owners/troubleshooting.md) |
| Access to the model provider, permissions of the GitHub Apps, missing images, storage, or a failed run | The [operator](../operators/troubleshooting.md) |

The tables for [merge](#merge-handoffs) and [publish](#publish-handoffs) handoffs name the person for each case.

## What to include when asking for help

Name the Work Item, its Pull Request with the current commit, the cause, and what changed since the handoff.
Keep keys, prompts, and private repository content out of public reports.

## Check CI after a human repair

When you fixed CI yourself on the Work Item's open Pull Request, choose **check** on the Work Item's page instead of **Resume**.
On GitHub, comment `/omnigrex check` on the Linked Issue or the Work Item's Pull Request; this needs repository write permission.
The shipped `development`, `planned-development`, and `slice` Workflows offer this action from Human Handoff and after completion.
The Workflow Definition with the action must be on the default branch.

The action starts a new Attempt at the `ci` Stage, with fresh budgets, and evaluates the Pull Request's latest commit, whoever pushed it.
It uses the checks already reported for that commit; you do not need an empty commit or another CI run when those checks passed.
It waits for unfinished checks, sends passing checks on to the Workflow's review Stages, and starts `ci_fix` when checks fail.
It skips neither CI nor review.
A push or passing checks alone leave the Work Item in Human Handoff.

Use **Resume** when the interrupted Stage still needs to do its work, such as when you supplied information that the Developer needs to finish a repair.
Resume restarts that Stage; **check** starts the CI gate instead, even when `ci_fix` was interrupted.
For a Workflow without this action, ask the repository owner to [declare it on the CI Stage](../reference/workflow-triggers.md#declared-actions).

## CI gate handoffs

A deadline means that the checks had not all finished, or could not be read, not that the code failed.

1. Look at the checks of the Pull Request's latest commit, and at the checks that the repository requires.
2. Repair a check that never starts, or the access to it.
3. Resume the interrupted CI gate, or use [**check**](#check-ci-after-a-human-repair) to start it directly: checks that finish late resume nothing by themselves.

After repairs that used up the budget, look at the failures first, and then repair them yourself or resume with a fresh budget.

## Merge handoffs

A merge Stage merges only the commit that the Reviewer approved, and hands off rather than merge anything else.
After the fix, resuming merges that commit without another review.

| What the details say | What to do |
| --- | --- |
| GitHub refused the merge, and the branch requires approving reviews | The repository owner lets the Developer App [merge past the required approvals](../repository-owners/merge-past-required-approvals.md); doctor reports it, too |
| GitHub denied reading the comparison or the branch policy, such as with HTTP 403 | The operator restores the Contents or Administration read permission of the [GitHub App setup](../operators/github-apps.md) |
| GitHub answered HTTP 404 for the comparison or the branch policy | The repository owner checks the base branch, and restores it if it was deleted |
| There is no approval to merge | Have the current commit reviewed |
| Omnigrex cannot read the reference to the Issue or the Pull Request | The operator investigates |
| The Pull Request has a new commit since the approval, or another base branch | Start a new review with an action of the Workflow; resuming alone hands off again |
| The Pull Request was closed | Reopen it |
| Somebody merged the Pull Request at another commit | Create a new Work Item for further work; this one stays open only with `close_on_merge: false` |
| The time ran out | Check the Pull Request on GitHub, repair a refused read that the details name, and resume |

A new review needs an action or another trigger that the Workflow allows [after a Human Handoff](../reference/resume-and-reactivation.md).
A conflict with the base branch is no handoff: the Workflow decides what follows, such as a Developer Stage that resolves it.

## Publish handoffs

A publish Stage writes a plan into the repository through a Pull Request of its own, the Side Pull Request, and hands off rather than write or merge anything else.

| What the details say | What to do |
| --- | --- |
| The Work Item holds no plan yet | Run the Planner Stage first |
| The path or the message does not fit the Work Item | The repository owner changes the [publish Stage](../reference/publish-stage.md) |
| Another branch's name, such as `omnigrex/publish`, blocks the Stage's branch | Rename or delete that branch, and resume |
| GitHub refused the merge, and the branch requires approving reviews | The repository owner lets the Developer App [merge past the required approvals](../repository-owners/merge-past-required-approvals.md) |
| GitHub denied the Developer App something with HTTP 403 | The operator checks the permissions of the [GitHub App setup](../operators/github-apps.md); for a ruleset, the repository owner repairs the policy |
| GitHub refused the branch, the commit, or the Pull Request otherwise, such as for push protection | Repair the policy, the plan, or the path, and resume |
| GitHub refused the comment that links the Side Pull Request, such as on a locked Issue | Unlock the Issue, and resume |
| A required check failed | When a rerun passes, resume; otherwise choose one of the two ways below |
| The Side Pull Request conflicts, is behind the default branch, or has somebody else's commit | Choose one of the two ways below |
| Somebody closed or merged the Side Pull Request | Resume: Omnigrex publishes the plan again unless the default branch already holds it |
| The time ran out | Check the Side Pull Request on GitHub, and resume |

When the Side Pull Request itself is the problem, there are two ways:

- **Let Omnigrex publish the plan again.**
  Close the Side Pull Request and resume.
  Omnigrex deletes its branch with every commit on it, and starts from the default branch.
- **Merge it yourself.**
  Review and merge it, and then resume.
  When what you merged differs from the plan, Omnigrex publishes the stored plan again, and that replaces your change once it is merged.

Omnigrex never merges a commit that somebody else pushed to the Side Pull Request, even one with exactly the plan.
To change the plan itself, have the Planner write a new revision.

## When Omnigrex says that it keeps retrying

A message of Omnigrex in the timeline, and on the Issue if there is one, can say that some of its work failed repeatedly and that it keeps retrying, such as stopping an interrupted agent.
That is not a Human Handoff: the work goes on by itself once a retry succeeds, and resuming does not help.
Ask the operator to look for the failure in the log.

Next: [Repository troubleshooting](../repository-owners/troubleshooting.md) or [operator troubleshooting](../operators/troubleshooting.md).
