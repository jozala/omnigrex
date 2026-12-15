# Planning

[User guide](README.md) · [Clarification and steering](clarification.md)

Omnigrex 2.0 ships no planning Workflow yet.
The Planner, which turns an idea into a confirmed plan before implementation, arrives with milestone M6; see the [M6 plan](../plans/omnigrex-2.0-m6-planner.md).
So far a repository's own Workflow Definition can give a `PLANNER` Agent Profile a Stage whose `plan_published` outcome publishes the plan, as the [repository configuration reference](../reference/repository-configuration.md#other-definition-rules) describes.
The legacy planning command `omnigrex:plan`, its labels, and its tools were removed with the legacy coordinator.

Until then, resolve product questions in the Issue before you start work, and write the Issue as [Your first Work Item](first-work-item.md) describes.
A Developer or Reviewer whose Stage allows it can still ask you questions during the work; see [clarification and steering](clarification.md).
