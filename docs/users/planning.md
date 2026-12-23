# Planning

[User guide](README.md) · [Clarification and steering](clarification.md) · [Commands and labels](commands.md)

A repository that adopts the [planned-development Workflow](../repository-owners/planning-workflow.md) lets a Planner write an implementation plan before any code is written.
The plan replaces the Issue description, you read it and give feedback, and implementation starts only when you say so.
A repository that adopts [new-Issue planning](../repository-owners/new-issue-planning.md) has the Planner publish the plan as a new Issue instead, as [Plan in a new Issue](#plan-in-a-new-issue) describes.
The legacy planning command `omnigrex:plan`, its labels, and its tools were removed with the legacy coordinator.

## Start planning

Write the Issue as [Your first Work Item](first-work-item.md) describes, then add the label `omnigrex:workflow:planned-development`; you need repository write permission or higher.
The Planner investigates the Issue and the repository while the Issue shows `omnigrex:planning`.
It may ask you a question on the Issue, as [clarification](clarification.md) describes, and continue with your answer.

When the plan is ready, Omnigrex replaces the Issue description with it and comments how to continue.
The Issue then shows `omnigrex:plan-ready`: nothing runs until you comment.
Your original description is gone from the Issue; GitHub keeps it in the description's edit history.

## Give feedback and replan

Write your feedback as a comment, or edit the plan in the description, then comment `/omnigrex replan`.
You can also put the feedback in the same comment, on the lines after `/omnigrex replan`.
The Planner reads the current description and the newest entries of the conversation that fit 16,000 characters, and can read older ones with `list_conversation`; it replaces the description with its new plan.
A new plan overwrites the description, including any edit you made to it while the Planner worked.
Each plan is also kept as a plan revision, P1, P2, and so on, which the Work Item's agents read with `get_plan`.
If your repository configures a Workflow that starts Work Items from this one, each started Work Item keeps reading the plan revision that was current when its Issue was created, its [Pinned plan](../reference/repository-configuration.md#pinned-plans-and-get_plan).
A replan updates this Work Item's own plan, and the Work Items whose Issues are created after it pin the new revision.
The Planner may plan five times per Attempt, the first plan and four replans; the next `/omnigrex replan` moves the Work Item to [Human Handoff](human-handoffs.md).

Replan only before `/omnigrex implement`.
A `/omnigrex replan` after implementation started does not stop the Developer: it waits until the current Stage ends, runs between Stages, and updates the plan, which the later Stages, such as CI repairs and review, then read.
Do not comment `/omnigrex implement` again after such a replan: the implementation runs once per Attempt, so a second `/omnigrex implement` after it started moves the Work Item to [Human Handoff](human-handoffs.md) and stops the Stage that is running.
The comment that follows each plan says so.

## Implement the plan

Comment `/omnigrex implement` to start the implementation; you need repository write permission or higher, and a command from anyone else, or from an App or bot, is ignored.
The Developer implements the plan in the Issue description and opens a pull request, and the work continues as in the [development Workflow](workflow-and-labels.md): CI, review, and repairs, with the same labels.

A command waits while a Stage runs.
If you comment `/omnigrex implement` while the Planner is still working, implementation starts once the plan is published and implements that plan, and `omnigrex:plan-ready` never shows.
If you comment `/omnigrex replan` and then `/omnigrex implement`, the Developer implements the new plan without anyone reading it first.

## Agents and the plan

Every agent of the Workflow reads the current description and the newest comments when its Turn starts.
The agent's prompt says that Omnigrex last wrote the description, so agents treat the plan as the requirement only where their Stage instructions say so, as the Developer's do.
If you replace the whole description with a text of your own, delete the hidden Omnigrex marker at its end too, so agents read it as your description.

## Plan in a new Issue

In a repository that adopted [new-Issue planning](../repository-owners/new-issue-planning.md), add the label `omnigrex:workflow:planning` to an Issue; you need repository write permission or higher.
The Planner may ask you questions in the Issue; then it publishes the plan as a new Issue, which starts with "Planned in #N", and Omnigrex links the new Issue from yours.
Read the plan, edit the new Issue if it needs a change, and add `omnigrex:workflow:development` to the new Issue to implement it; your Issue stays open until you close it.
The agents of the development Workflow read the new Issue as opened by Omnigrex, and their Stage instructions name its description as the requirement, also when Omnigrex wrote it.

A repository's own Workflow Definition can also give a `PLANNER` Agent Profile a Stage whose `plan_published` outcome publishes the plan elsewhere, as the [repository configuration reference](../reference/repository-configuration.md#other-definition-rules) describes.
