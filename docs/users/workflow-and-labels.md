# How work runs

[User guide](README.md) · [Documentation hub](../README.md)

This page answers what happens when you start work again, push to the Pull Request, close a Work Item, or merge.
The budgets are those of the [development Workflow](../repository-owners/development-workflow.md); a repository with a Workflow of its own chooses its own.
[Commands and labels](commands.md) lists what each step is on GitHub.

## Attempts

Each start of a Workflow is an **Attempt**.
An Attempt runs the Workflow Definition that was on the default branch when it started, also when the branch changes later.
It ends when the work completes, stops in a Human Handoff, or is cancelled.
A new Attempt has fresh budgets; the conversation, the plans, and the open Pull Request carry over.

```mermaid
stateDiagram-v2
  state "Human Handoff" as handoff
  [*] --> Active: start a Workflow
  Active --> Completed: the Workflow reaches its result
  Active --> handoff: a person has to act
  Active --> Cancelled: the Work Item is closed
  handoff --> Active: resume, as a new Attempt
  Completed --> Active: start again, as a new Attempt
```

## Start work again

| Where the Work Item is | What starts it again |
| --- | --- |
| Human Handoff | **Resume** goes on [where it stopped](human-handoffs.md#resume-the-work) |
| Completed | **Resume** starts the same Workflow from its first Stage, with the open Pull Request |
| Completed, or Human Handoff | **Start a Workflow** starts another one |
| Closed | **Reopen** first; then it is Dormant |
| Dormant | **Resume** goes on after a Human Handoff, and otherwise starts the same Workflow from its first Stage; **Start a Workflow** starts the same or another one from its first Stage |

While an Attempt is active, also an idle one or one that waits for your answer, no other Workflow can start.
Wait for its end, or close and reopen the Work Item to end it.

In the same Workflow every agent goes on in its Agent Session and remembers its work.
The agents of another Workflow start with Sessions of their own.

Nothing starts:

- after the Pull Request was merged, because a Work Item has one Pull Request: create a new Work Item,
- while the last agent of the ended Attempt is still stopping: try again a little later, and
- for a Workflow that only a Dispatcher may start; see [`started_by`](../reference/started-work-items.md).

A Workflow can also let a push, a label, a Review, or an action start work again.
In the shipped Workflows `development` and `planned-development`, a push to the Pull Request of a completed Work Item does, and so does a [request for changes](#new-commits-and-reviews).

### On GitHub

`omnigrex:run` is **Resume**, on the Issue or on the Work Item's Pull Request.
The label `omnigrex:workflow:<name>` is **Start a Workflow**.
Omnigrex removes the label of an earlier Workflow, and removes one that cannot start and says why.
Adding the label of the same Workflow again starts nothing, except on a dormant Work Item: remove it there, and add it again.
You need write permission; a label from somebody without it is ignored and stays.

## Budgets and retries

One Attempt of the development Workflow allows three repairs of failed checks and two rounds of changes after a Review, whether the Reviewer or a person requested them.
The next failure moves the Work Item to Human Handoff.
Checks that pass in between do not refill the budget.
When you request changes on a completed Work Item, a new Attempt starts with a full budget.

When an Agent Turn fails for a technical reason, such as a crash, Omnigrex repeats it once by default, without using the budget.
By default two agents work at the same time in an installation, so a Stage can wait for its turn.

## Waiting for checks

After the Developer published, the `ci` Stage waits for the checks that the branch protection or the rulesets of the base branch require, or for every check when none is required.
No agent runs meanwhile.
Checks that have not finished after 2 hours move the Work Item to Human Handoff.
The [CI gate reference](../reference/ci-gate.md) says which results pass.

## New commits and Reviews

An approval counts for one commit.
When you push to the Pull Request while the Workflow runs or after it completed, the checks and the Reviewer look at the new commit.
During a Human Handoff a push starts nothing, and **Resume** goes on with the new commit.

When you request changes, in the UI or in a review on GitHub, the Developer addresses them, also after the work completed, and then the checks and the Reviewer look at the new commit.
An approval and a mere comment of yours start nothing.
While another Stage runs, your request waits, and it is lost when the Reviewer approves, the work moves to Human Handoff, or the Pull Request gets a new commit first: look at the current commit, and request the changes again if you still need them.
After two rounds of changes in the Attempt it does not wait, but stops the running Stage and moves the work to Human Handoff: choose **Resume**, which starts that Stage again, and then request the changes again, unless the stopped Stage was `review_fix`, which reads your request.
The UI warns you before you send the request, and GitHub does not.
That is so in the shipped Workflows `development` and `planned-development`; [another Workflow](../repository-owners/development-workflow.md#when-a-person-requests-changes) can differ.

Your own Review does not withdraw the Reviewer's approval, and neither does dismissing the Reviewer's review on GitHub.
That matters in a Workflow with a [merge Stage](../reference/merge-stage.md), which merges what the Reviewer approved.
To stop such a merge, close the Pull Request or the Work Item.

## Close and reopen

**Close** ends a Work Item from any state.
A running agent stops, a question waits no longer, and the Agent Sessions are deleted after a retention period, 30 days by default.
A Linked Issue is closed, too, and closing the Issue closes the Work Item.

**Reopen** starts nothing: the Work Item is Dormant until you [start work again](#start-work-again).
If the Sessions still exist, the agents go on in them; otherwise they begin as new ones, and Omnigrex waits until a deletion that has begun is done.
A Work Item whose Pull Request you closed without merging goes on from the branch `omnigrex/w-<n>`.

Answers and corrections to questions of the earlier Attempt do not reach the new one.

Closing a Work Item closes none that a Dispatcher started from it.
They go on, and a comment names those that are open; see [Closing a Source Work Item](../reference/started-work-items.md#closing-a-source-work-item).

When a Work Item and its Issue differ, because GitHub collaboration was off for a while, see [One closed, the other open](../operators/github-collaboration.md#one-closed-the-other-open).

## After a merge

Omnigrex closes the Work Item, and its Issue, once the Pull Request was merged, whoever merged it.
An Attempt that is still active then is cancelled.
Closing the Pull Request without merging it does not close the Work Item.

Omnigrex learns of the merge from GitHub.
If that message is lost, the Work Item stays open: choose **Close**.

A Workflow with [`close_on_merge: false`](../reference/merge-stage.md#closing-after-a-merge) keeps the Work Item open.
No agent starts on it any more, so create a new one for further work.
What needs no agent is still possible while the work is active, such as an action that publishes a plan.
When nothing is left to do, close the Work Item, also when a question is still open: nobody has to answer it.
Do not write a closing keyword such as `Fixes #12` into its Pull Request or a commit, because GitHub then closes the Issue, which closes the Work Item.

## Side Pull Requests

A Workflow with a [publish Stage](../reference/publish-stage.md) writes a plan into the repository through a Side Pull Request, from the branch `omnigrex/publish/w-<n>/<stage>`.
It is not the Change Proposal of the Work Item: Reviews, pushes, commands, and labels on it start nothing, and its merge closes nothing.
When the Stage does not merge it itself, you review and merge it.

## When labels and commands do nothing

Your operator can turn [GitHub collaboration](../operators/github-collaboration.md) off.
Then nothing on an Issue reaches Omnigrex, and labels and `/omnigrex` commands do nothing, without an answer.
Pushes, Reviews, and plain comments on the Pull Request still count, and everything else is in the UI.
Once it is on again, repeat what Omnigrex should know: it does not read what happened on the Issues meanwhile.

Next: [Commands and labels](commands.md).
