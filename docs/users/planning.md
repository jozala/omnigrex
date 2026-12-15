# Planning

[User guide](README.md) · [Clarification and steering](clarification.md)

The Planner turns an Issue into an implementation plan before anyone implements it.
In a repository that adopted [new-Issue planning](../repository-owners/new-issue-planning.md), add the label `omnigrex:workflow:planning` to an Issue.
The Planner may ask you questions in the Issue; then it publishes the plan as a new Issue, which starts with "Planned in #N", and Omnigrex links the new Issue from yours.
Read the plan, edit the new Issue if it needs a change, and add `omnigrex:workflow:development` to the new Issue to implement it; your Issue stays open until you close it.
A repository's own Workflow Definition can also give a `PLANNER` Agent Profile a Stage whose `plan_published` outcome publishes the plan elsewhere, as the [repository configuration reference](../reference/repository-configuration.md#other-definition-rules) describes.
The legacy planning command `omnigrex:plan`, its labels, and its tools were removed with the legacy coordinator.

Without planning, resolve product questions in the Issue before you start work, and write the Issue as [Your first Work Item](first-work-item.md) describes.
A Developer or Reviewer whose Stage allows it can still ask you questions during the work; see [clarification and steering](clarification.md).
