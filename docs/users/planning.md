# Planning

[User guide](README.md) · [Questions and instructions](clarification.md) · [Commands and labels](commands.md)

A Planner can write an implementation plan before any code is written.
You read the plan, give feedback, and the implementation starts only when you say so.
This needs the [planned-development Workflow](../repository-owners/planning-workflow.md) in your repository.
Some repositories plan into [a new Work Item](#plan-in-a-new-work-item) instead.

## Start planning

Create a Work Item as in [your first Work Item](first-work-item.md#1-create-the-work-item), and choose the Workflow `planned-development`.
The Planner investigates the description and the repository, and may [ask you questions](clarification.md).

When the plan is ready, it replaces the description, and the state becomes **Idle**: nothing runs until you choose the next step.
Home lists the Work Item under **Needs you**.
Your own description is not lost: Omnigrex keeps every revision, and the Issue, if there is one, shows it in its edit history.

Every plan is also kept under **Plan revisions**, as P1, P2, and so on.

## Give feedback and replan

1. Read the plan in the description.
2. Choose **Add a note** beside **replan** and write your feedback there, or change the plan yourself with **Edit**.
   Comments that you wrote on the Work Item count, too.
3. Choose **replan**.

The Planner reads the current description and the conversation, and replaces the description with a new plan.
It overwrites what you edited while it worked.
In one Attempt it can plan five times: the first plan and four more.
One more moves the Work Item to [Human Handoff](human-handoffs.md).

## Implement the plan

Choose **implement**.
The Developer implements the plan in the description and opens a Pull Request, and the work goes on as in [your first Work Item](first-work-item.md#5-look-at-the-result), with checks, repairs, and a review.

**Choose implement only once.**
The button stays available while the implementation runs, but a second time stops the running work and moves the Work Item to Human Handoff, because the implementation runs once per Attempt.
The page says so beside the button before you choose it.
To tell the Developer something, send an [instruction](clarification.md#give-an-instruction) instead.

Replan before you implement, and not after: a replan after the implementation started does not stop the Developer.
It waits until the running Stage ends, and changes the plan that the later repairs and the review read.

An action that you choose while a Stage runs waits for its end, and the page then says for which Stage it waits.
So **implement** during planning starts the implementation as soon as the plan is there, without anybody having read it.

## On GitHub

Add the label `omnigrex:workflow:planned-development` to an Issue to start; the Issue shows `omnigrex:planning`, and then `omnigrex:plan-ready` when the plan is in its description.
Then comment `/omnigrex replan`, with your feedback on the lines below, or `/omnigrex implement`.
Everything above holds for the commands, too: use `/omnigrex replan` only before `/omnigrex implement`, and `/omnigrex implement` only once.
You need write permission in the repository.

## Agents and the plan

Every agent reads the current description when it starts, and earlier plans with `get_plan`.
Agents treat the plan as the requirement where their Stage's instructions say so, as those of the shipped Workflows do.
Whoever last changed the description counts as its author, so a plan that you edited is yours for them.
A Work Item that a Workflow starts from this one keeps the plan that was current then, its [Pinned plan](../reference/started-work-items.md#pinned-plans-and-get_plan).

## Plan in a new Work Item

In a repository with [new-Issue planning](../repository-owners/new-issue-planning.md), the Workflow `planning` leaves your Work Item as it is.
Start it in the UI, or with the label `omnigrex:workflow:planning` on an Issue.
When the plan is ready, Omnigrex creates a new Work Item with your title and the plan as its description.
If yours has an Issue, the new one gets an Issue, too, below yours.

1. Find the new Work Item on Home: open **Other Work Items**, and choose the state **Not started**.
2. Read the plan, and edit the description if it needs a change.
3. Start `development` on it, in the UI or with the label `omnigrex:workflow:development` on its Issue.

Your first Work Item stays open until you close it.

A repository can also publish plans elsewhere; see [published output](../reference/workflow-outcomes-and-actions.md).
