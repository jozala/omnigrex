# Workflow and labels

[User guide](README.md) · [Documentation hub](../README.md)

The labels and loops below are those of the [development Workflow](../repository-owners/development-workflow.md) with its legacy label names; a repository that defines its own Workflow chooses its own Stages, budgets, and the labels that show its states, or none.

## Read the labels

[Commands and labels](commands.md) lists every label that you add and every label that Omnigrex shows, with what each means and which templates use it, and every `/omnigrex` command.
The development Workflow starts with its binding label `omnigrex:workflow:development`, shows its active Stage and state through the labels that its Definition declares as [state indicators](../reference/repository-configuration.md#state-indicators), and resumes with `omnigrex:run`.
These labels are observations maintained by Omnigrex, not commands to force a transition.

## Start or resume work

Add the binding label to the Work Item Issue to start the Workflow; you need repository write permission or higher.
A Workflow whose [`started_by`](../reference/repository-configuration.md#started-work-items) lists no `human` starts only from a Dispatcher Stage of the Workflows it names, so its binding label is removed with a comment that says why.
The binding starts an Attempt with the Workflow Definition on the default branch at that time, and the Attempt keeps that Definition even if the default branch changes.
Different Workflows can run on the same Work Item one after another, such as `development` and then one of your own that revises its pull request.
The shipped `planning` Workflow is no such pair with `development`: it publishes the plan as a [new Work Item](planning.md#plan-in-a-new-work-item), and development goes on there.
Add the binding label of the next Workflow whenever no Attempt is active: after the last one completed, or in a Human Handoff.
Omnigrex removes the earlier Workflow's binding label; the conversation, the plans, and the open pull request carry over, and the agents of the new Workflow start with Agent Sessions of their own.
While an Attempt is active, also an idle one or one that waits for your answer, the binding label of another Workflow is removed again, and a comment names the active Attempt: add the label again once it has ended, or close and reopen the Issue to end it.
To run the same Workflow again on an open Issue, use `omnigrex:run`: adding its binding label again does nothing.
After a Human Handoff, add `omnigrex:run` to the Issue or to the Work Item's pull request; see [Human handoffs](human-handoffs.md#resume-in-the-configurable-coordinator).
After the Attempt completed, `omnigrex:run` starts a new Attempt with the Stage of `workflow.started`, on the Workflow Definition currently on the default branch; Omnigrex removes the label, and the new Attempt continues the open pull request.
An `omnigrex:run` added by someone with less than write permission is ignored and stays on the Issue.
Each new Attempt has fresh budgets, and every agent continues its own Agent Session.

## When labels and commands do nothing

The operator of your installation can turn GitHub collaboration off.
Then nothing on an Issue reaches Omnigrex, and labels and `/omnigrex` commands do nothing, also on a pull request: they stay as they are, without an answer.
Your pushes, reviews, and plain comments on the pull request still count.
You start Work Items and answer questions [in Omnigrex itself](../reference/repository-configuration.md#acting-in-omnigrex-itself) meanwhile, which its UI does not offer yet: until a later release does, nobody can start or answer while it is off, but the page of a Work Item there runs declared actions, resumes, closes, reopens, and takes Reviews.
Once the operator turns it on again, what you do from then on counts, and the comments and labels that you added to the Issue before do not: repeat a comment that Omnigrex should know, and remove and add a label that should start something.
[GitHub collaboration](../operators/github-collaboration.md) has the details.

## Budgets and retries

Each Attempt allows three CI repairs and two rounds of requested changes; the next CI failure or changes-requested review moves the Work Item to Human Handoff.
A passing CI run does not reset the CI repair budget.
A Turn that fails for an infrastructure cause, such as a crashed runtime, is retried in the same Agent Session under the installation's retry limit, one retry by default, without using a budget.
Default deployment settings allow two concurrent Agent Turns with a two-hour timeout per Turn.

## Changed Pull Request heads

Approval belongs to a particular head, not every later revision.
A push to the Pull Request while the Workflow runs, or after it completed, makes the `ci` Stage evaluate the new head and the Reviewer review it again.
During a Human Handoff, a push only moves the tracked head; `omnigrex:run` resumes the work on it.

Dismissing the Reviewer's review on GitHub changes nothing in Omnigrex: its approval stands, and a [merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages) still merges the approved head, unless GitHub's branch protection refuses it, which hands off with [`MERGE_REFUSED`](human-handoffs.md#merge-handoffs).
A review of your own that requests changes does not withdraw that approval by itself either.
To stop the merge, close the pull request, which moves the Work Item to Human Handoff, or close the Issue, which ends the Attempt.

## Waiting for CI before review

After the Developer publishes the Pull Request, the `ci` Stage waits for the checks that branch protection or rulesets require on the base branch, or for every observed check when none is required.
While it waits, the Issue shows `omnigrex:waiting-for-ci`, and no agent runs.
Passing checks start the review, failing checks start a CI repair, and checks that have not finished after 2 hours move the Work Item to Human Handoff.
See the [CI gate reference](../reference/repository-configuration.md#ci-gate-github_checks-stages) for which conclusions pass or fail.

## Side Pull Requests

A Workflow with a [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages) writes the Work Item's plan into the repository through a Side Pull Request from the branch `omnigrex/publish/w-<n>/<stage>`, and a comment on the Issue links it.
A Side Pull Request is not the Work Item's Change Proposal: reviews and pushes on it start nothing, [Commands and labels](commands.md#write-a-command) says what `/omnigrex` commands on it do, `omnigrex:run` on it resumes nothing, and merging it closes no Issue and does not stop the Work Item.
When the Stage has no `merge`, you review and merge it yourself; publishing again adds a commit while it is open, or opens a new one after you merged or closed it.

## Close and reopen an Issue

Closing the Issue ends its Work Item from any state: Omnigrex stops a running Agent Turn, stops waiting for answers to an open question, so a later answer continues nothing, removes its Stage and waiting labels, runs the Workflow's `on_cancel` actions, and schedules the Work Item's Agent Sessions for deletion.
Closing the Issue of a Source Work Item closes none of the Work Items that a Dispatcher started from it: they continue, and Omnigrex comments on the closed Issue with the names of those that are open, such as W-12, without links, so you can close those whose work should stop; their Issues are the open sub-issues of the closed one; see [Closing a Source Work Item](../reference/repository-configuration.md#closing-a-source-work-item).
The default retention period is 30 days.
A completed Attempt, or one in Human Handoff, stays as it is, and `on_cancel` does not run for it.
Closing the Issue of a Started Work Item, one that a Dispatcher started, sends `work_item.closed` to its Source Work Item, whatever the state of its Attempt; see [Events to the Source Work Item](../reference/repository-configuration.md#events-to-the-source-work-item).
See [After a merge](#after-a-merge) for the closing that follows a merge.
Reopening the Issue leaves the Work Item dormant: nothing runs, and answers to an earlier question round are ignored.
The reopened Issue can run the same Workflow again or another one.
To start the same Workflow again, remove and add its binding label `omnigrex:workflow:<name>`: the new Attempt starts with the Stage of `workflow.started`, cancels the scheduled deletion, and continues the same Agent Sessions.
This needs the Workflow's `started_by` to admit a start by a human, unless it is the Workflow that a Dispatcher started the Work Item into, whose binding label restarts it either way.
To switch to another Workflow, add that Workflow's binding label: Omnigrex removes the earlier Workflow's binding label and the labels it showed, and the new Attempt starts with the Stage of `workflow.started` of the new Workflow, whose agents start with Agent Sessions of their own.
The new Workflow's `started_by` must admit a start by a human, unless it is the Workflow that a Dispatcher started the Work Item into, and a Started Work Item keeps its link to its Source Work Item; see [Started Work Items](../reference/repository-configuration.md#started-work-items).
`omnigrex:run` also starts work again: it resumes an Attempt that was in Human Handoff where it stopped, and restarts a cancelled one with the Stage of `workflow.started`.
A label, command, review, or push that the Workflow marks with `reactivates`, whatever states it names, starts its own Stage.
The new Attempt continues an open pull request, adopts the one the agent opened but never reported, or works on the branch `omnigrex/w-<n>` when its pull request was closed, as a [resume](human-handoffs.md#resume-in-the-configurable-coordinator) does.
If that pull request was merged, nothing starts, whichever Workflow you ask for, and a comment asks for a new Issue.
While the Turn that the closure stopped is still finishing, nothing starts either, and a comment asks you to try again once it has finished: the binding label of the Issue's own Workflow stays on it, so remove it and add it again, and the one of another Workflow is removed.
While the Work Item is closed, such as with its Issue, `omnigrex:run` and reactivating triggers start nothing: Omnigrex removes the label and explains in a comment that the Issue is closed.
When the Work Item and its Issue differ because GitHub collaboration was off, [One closed, the other open](../operators/github-collaboration.md#one-closed-the-other-open) says which of the two counts.
Adding the binding label again while the Issue is closed starts nothing either, and a comment says that the Issue is closed: the binding label of the Issue's own Workflow stays on it, so reopen the Issue, then remove the label and add it again, and the one of another Workflow is removed.
An answer that you gave to a question of the earlier Attempt and that no agent received before the work stopped is not delivered to the new Attempt; answer its own questions instead.
An `/omnigrex amend` of an answer to a question of the earlier Attempt is not delivered to the new Attempt either; use `/omnigrex steer` to change the new Attempt's direction.

Once physical collection of the Agent Sessions has started, it is irrevocable: the new Attempt waits for it to finish, then starts each agent as a new identity with a fresh Agent Session.
If the collection takes too long, the Attempt moves to Human Handoff before any Agent Turn, and `omnigrex:run` resumes it once the collection finished.
Ask the operator about installation-specific [retention settings](../operators/retention.md).

## After a merge

Omnigrex closes the Work Item, and then its Issue, once its pull request was merged, whoever merged it: a merge Stage, you, or someone else.
After a merge Stage, the actions of its `merged` outcome run first, such as a comment; when one of them fails for good, the Work Item is closed all the same.
An Attempt that is still active when a person merges is cancelled, as when you close the Issue.
Closing the pull request without merging it does not close the Work Item.
Omnigrex learns of your merge from GitHub's webhook.
If that is lost, a CI gate or a merge Stage that still waits finds the merge when it next looks at the pull request, or GitHub closes the Issue for the pull request's `Closes #<number>`; otherwise you close the Issue yourself.

A Workflow with [`close_on_merge: false`](../reference/repository-configuration.md#closing-after-a-merge) keeps the Work Item and its Issue open after the merge.
Write no closing keyword for the Issue, such as `Fixes #12`, into the pull request or a commit then: GitHub would close the Issue, which ends the Work Item.
No Workflow starts on it any more, because a Work Item has one pull request, and an action that needs an open pull request is refused; both say that it was merged.
Open a new Issue for further work.

Next: [Human handoffs](human-handoffs.md).

## Waiting for human input

`omnigrex:waiting-for-input` appears alongside the Stage label on the Work Item Issue only, not its Change Proposal.
It covers [clarification](clarification.md) from a Developer, a Reviewer, a Planner, or a Dispatcher.
The latest question round explains which response is needed; no separate progress comment is added.
This is an observation, not an activation command or Human Handoff.

An admitted response, including a partial answer, clears the indication when continuation queues, before the next Agent Turn starts.
A subsequent genuine request for input restores it.
Rejected commands, unrelated comments, edits, deletions and replayed earlier responses do not clear a newer wait.
Active execution, queued work, a completed Attempt, Human Handoff, and closed or dormant Work Items are not human-input waits.

Updates reconcile durably and eventually after GitHub calls, retries and restarts; a label is not an atomic execution-state guarantee.
This differs from the [CI wait](#waiting-for-ci-before-review), which requires no human response, and from [Human Handoff](human-handoffs.md), which stops autonomous progress for recovery.
