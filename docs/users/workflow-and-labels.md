# Workflow and labels

[User guide](README.md) · [Documentation hub](../README.md)

The labels and loops below are those of the [development Workflow](../repository-owners/development-workflow.md) with its legacy label names; a repository that defines its own Workflow chooses its own Stages, budgets, and the labels that show its states, or none.

## Read the labels

| Label | Meaning |
| --- | --- |
| `omnigrex:workflow:development` | Binding label: a human adds it to start the Workflow on the Issue |
| `omnigrex:run` | Human command, on the Issue or on the Work Item's pull request, that resumes a Work Item in Human Handoff, starts a new Attempt of a completed one, or restarts a dormant one |
| `omnigrex:developing` | A Developer Stage (`development`, `ci_fix`, or `review_fix`) is working |
| `omnigrex:waiting-for-ci` | The `ci` Stage waits for the Pull Request's checks; no agent runs |
| `omnigrex:reviewing` | The Reviewer is working |
| `omnigrex:waiting-for-input` | An agent waits for your answer to its question |
| `omnigrex:pr-ready` | The Attempt completed: the Reviewer approved the current head |
| `omnigrex:needs-human` | Autonomous progress stopped in a Human Handoff |
| `omnigrex:workflow:planned-development` | Binding label of the [planned-development Workflow](planning.md), which plans before it implements |
| `omnigrex:workflow:planning` | Binding label of the [new-Issue planning](planning.md#plan-in-a-new-issue) Workflow, which publishes the plan as a new Issue |
| `omnigrex:planning` | In the planned-development and new-Issue planning Workflows: the Planner is writing the plan |
| `omnigrex:plan-ready` | In the planned-development Workflow: the plan is in the Issue description, and nothing runs until you comment `/omnigrex implement` or `/omnigrex replan` |

Omnigrex shows every label on the Issue only, not on the Pull Request.
The state labels are observations maintained by Omnigrex, not commands to force a transition: it removes a Stage status label, `omnigrex:waiting-for-input`, `omnigrex:plan-ready`, `omnigrex:pr-ready`, or `omnigrex:needs-human` that does not match the Work Item's state, whoever added it, and adds back one that you remove while its state lasts.
The Workflow Definition declares these labels as its [state indicators](../reference/repository-configuration.md#state-indicators).
GitHub is the human-facing interface; PostgreSQL is the operational ledger.

## Start or resume work

Add the binding label to the Work Item Issue to start the Workflow; you need repository write permission or higher.
A Workflow whose [`started_by`](../reference/repository-configuration.md#started-work-items) lists no `github_label` starts only from a Dispatcher Stage of the Workflows it names, so its binding label is removed with a comment that says why.
The binding starts an Attempt with the Workflow Definition on the default branch at that time, and the Attempt keeps that Definition even if the default branch changes.
While the Workflow runs, and after it completed or stopped in a Human Handoff, a second, different binding label on the same Issue is rejected with a comment: the binding lasts until the Issue is closed.
After a Human Handoff, add `omnigrex:run` to the Issue or to the Work Item's pull request; see [Human handoffs](human-handoffs.md#resume-in-the-configurable-coordinator).
After the Attempt completed, `omnigrex:run` starts a new Attempt with the Stage of `workflow.started`, on the Workflow Definition currently on the default branch; Omnigrex removes the label, and the new Attempt continues the open pull request.
An `omnigrex:run` added by someone with less than write permission is ignored and stays on the Issue.
Each new Attempt has fresh budgets, and every agent continues its own Agent Session.

## Budgets and retries

Each Attempt allows three CI repairs and two rounds of requested changes; the next CI failure or changes-requested review moves the Work Item to Human Handoff.
A passing CI run does not reset the CI repair budget.
A Turn that fails for an infrastructure cause, such as a crashed runtime, is retried in the same Agent Session under the installation's retry limit, one retry by default, without using a budget.
Default deployment settings allow two concurrent Agent Turns with a two-hour timeout per Turn.

## Changed Pull Request heads

Approval belongs to a particular head, not every later revision.
A push to the Pull Request while the Workflow runs, or after it completed, makes the `ci` Stage evaluate the new head and the Reviewer review it again.
During a Human Handoff, a push only moves the tracked head; `omnigrex:run` resumes the work on it.

## Waiting for CI before review

After the Developer publishes the Pull Request, the `ci` Stage waits for the checks that branch protection or rulesets require on the base branch, or for every observed check when none is required.
While it waits, the Issue shows `omnigrex:waiting-for-ci`, and no agent runs.
Passing checks start the review, failing checks start a CI repair, and checks that have not finished after 2 hours move the Work Item to Human Handoff.
See the [CI gate reference](../reference/repository-configuration.md#ci-gate-github_checks-stages) for which conclusions pass or fail.

## Side Pull Requests

A Workflow with a [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages) writes the Issue's plan into the repository through a Side Pull Request from the branch `omnigrex/publish/issue-<number>/<stage>`, and a comment on the Issue links it.
A Side Pull Request is not the Issue's Change Proposal: reviews and pushes on it start nothing, the [command reference](../reference/commands.md#work-item-collaboration-commands) says what `/omnigrex` commands and `omnigrex:run` on it do, and merging it closes no Issue and does not stop the Work Item.
When the Stage has no `merge`, you review and merge it yourself; publishing again adds a commit while it is open, or opens a new one after you merged or closed it.

## Close and reopen an Issue

Closing the Issue ends its Work Item from any state: Omnigrex stops a running Agent Turn, stops waiting for answers to an open question, so a later answer continues nothing, removes its Stage and waiting labels, runs the Workflow's `on_cancel` actions, and schedules the Work Item's Agent Sessions for deletion.
Closing the Issue of a Source Work Item closes none of the Work Items that a Dispatcher started from it: they continue, and Omnigrex comments on the closed Issue with a link to each one that is open, so you can close those whose work should stop; see [Closing a Source Work Item](../reference/repository-configuration.md#closing-a-source-work-item).
The default retention period is 30 days.
A completed Attempt, or one in Human Handoff, stays as it is, and `on_cancel` does not run for it.
Closing the Issue of a Started Work Item, one that a Dispatcher started, sends `work_item.closed` to its Source Work Item, whatever the state of its Attempt; see [Events to the Source Work Item](../reference/repository-configuration.md#events-to-the-source-work-item).
When a merge Stage's merge into the default branch closes the Issue, which the pull request's `Closes #<number>` makes GitHub do, the merge's outcome is still recorded and runs its actions: it completes the Attempt when the Workflow lets it end the Attempt, and otherwise the closure then cancels the Attempt, runs `on_cancel`, and starts no further Stage; see [Merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages).
Reopening the Issue leaves the Work Item dormant: nothing runs, and answers to an earlier question round are ignored.
Closing the Issue ends its Workflow, so the reopened Issue can be bound again, to the same Workflow or to another one.
To start the same Workflow again, remove and add its binding label `omnigrex:workflow:<name>`: the new Attempt starts with the Stage of `workflow.started`, cancels the scheduled deletion, and continues the same Agent Sessions.
This needs the Workflow's `started_by` to admit a human binding, unless it is the Workflow that a Dispatcher started the Work Item into, whose binding label restarts it either way.
To switch to another Workflow, add that Workflow's binding label: Omnigrex removes the earlier Workflow's binding label and the labels it showed, and the new Attempt starts with the Stage of `workflow.started` of the new Workflow, whose agents start with Agent Sessions of their own.
The new Workflow's `started_by` must admit a human binding, unless it is the Workflow that a Dispatcher started the Work Item into, and a Started Work Item keeps its link to its Source Work Item; see [Started Work Items](../reference/repository-configuration.md#started-work-items).
`omnigrex:run` also starts work again: it resumes an Attempt that was in Human Handoff where it stopped, and restarts a cancelled one with the Stage of `workflow.started`.
A label, command, review, or push that the Workflow marks with `reactivates`, whatever states it names, starts its own Stage.
The new Attempt continues an open pull request, adopts the one the agent opened but never reported, or works on the branch `omnigrex/issue-<number>` when its pull request was closed, as a [resume](human-handoffs.md#resume-in-the-configurable-coordinator) does.
If that pull request was merged, nothing starts, and a comment asks for a new Issue.
While the Turn that the closure stopped is still finishing, nothing starts either, and a comment asks you to try again once it has finished: the binding label stays on the Issue, so remove it and add it again.
While the Issue is closed, `omnigrex:run` and reactivating triggers start nothing: Omnigrex removes the label and explains in a comment that the Issue is closed.
Adding the binding label again while the Issue is closed starts nothing either, and a comment says that the Issue is closed: the binding label stays on the Issue, so reopen the Issue, then remove the label and add it again.
An answer that you gave to a question of the earlier Attempt and that no agent received before the work stopped is not delivered to the new Attempt; answer its own questions instead.
An `/omnigrex amend` of an answer to a question of the earlier Attempt is not delivered to the new Attempt either; use `/omnigrex steer` to change the new Attempt's direction.

Once physical collection of the Agent Sessions has started, it is irrevocable: the new Attempt waits for it to finish, then starts each agent as a new identity with a fresh Agent Session.
If the collection takes too long, the Attempt moves to Human Handoff before any Agent Turn, and `omnigrex:run` resumes it once the collection finished.
Ask the operator about installation-specific [retention settings](../operators/retention.md).

Next: [Human handoffs](human-handoffs.md).

## Waiting for human input

`omnigrex:waiting-for-input` appears alongside the Stage label on the Work Item Issue only, not its Change Proposal.
It covers [clarification](clarification.md) from a Developer, a Reviewer, a Planner, or a Dispatcher.
The latest published question round explains which response is needed; no separate progress comment is added.
This is an observation, not an activation command or Human Handoff.

An admitted response, including a partial answer, clears the indication when continuation queues, before the next Agent Turn starts.
A subsequent genuine request for input restores it.
Rejected commands, unrelated comments, edits, deletions and replayed earlier responses do not clear a newer wait.
Active execution, queued work, a completed Attempt, Human Handoff, and closed or dormant Work Items are not human-input waits.

Updates reconcile durably and eventually after GitHub calls, retries and restarts; a label is not an atomic execution-state guarantee.
This differs from the [CI wait](#waiting-for-ci-before-review), which requires no human response, and from [Human Handoff](human-handoffs.md), which stops autonomous progress for recovery.
