# Use Omnigrex through GitHub

Use this guide when your repository is already connected and you want agents to do work in it.
You work with GitHub Issues, Pull Requests, labels, and comments; [the UI of Omnigrex's own](../reference/deployment-configuration.md#the-ui-listener) shows Work Items, has an inbox of those that need a person, and lets you [create and start them, move them forward, and answer agents](../reference/repository-configuration.md#acting-in-omnigrex-itself), also without an Issue.
You do not need deployment access or provider credentials.

The guides below follow the [development Workflow](../repository-owners/development-workflow.md), which reproduces the legacy Workflow, and the planning guide follows the two planning templates; a repository with its own Workflow Definition may use other Stages and labels.
A repository that adopted [milestone delivery](../repository-owners/deliver-a-milestone.md) lets a Planner design a milestone with you and a Dispatcher deliver it in slices, each a Work Item of its own.

## Start here

1. [Your first Work Item](first-work-item.md): prepare an Issue, start work, and review the result.
2. [Workflow and labels](workflow-and-labels.md): understand state, review budgets, and closing or reopening work.
3. [Planning](planning.md): let a Planner write a plan, give feedback, and start the implementation.
4. [Human handoffs](human-handoffs.md): resolve blockers and explicitly reactivate automation.
5. [Commands and labels](commands.md): every `/omnigrex` command and Omnigrex label in one place.

If the repository is not ready, ask its owner to follow [Connect a repository](../repository-owners/connect-a-repository.md).

## What you supervise

Omnigrex keeps a **Work Item** of its own for each piece of work.
Binding an Issue to a Workflow creates one, and the Issue becomes its **Linked Issue**.
The two mirror each other: the title, the description, whether they are closed, what people say and do, and what agents say, as [mirroring to the Linked Issue](../reference/repository-configuration.md#mirroring-to-the-linked-issue) describes.
A Work Item has a reference such as `W-12`, which its branch and its Pull Requests carry; the number is not the Issue's.
Omnigrex coordinates its **Workflow** through Developer and Reviewer agents and publishes a **Change Proposal** as a Pull Request.
A Workflow that plans first also runs a Planner agent.
The agents have separate persistent Agent Sessions and separate GitHub App identities for development and reviews.
You remain responsible for assessing the result and deciding whether to merge it, unless the Workflow has a [merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages), which merges the head that the Reviewer approved; then you are responsible for the Workflow and branch rules that let it merge.

## Pages that update by themselves

In Omnigrex's own UI, the overview, the inbox, and the page of a Work Item show what changes a few seconds later, whoever changed it, so you do not have to load them again.
While an agent works, the overview and the page of a Work Item also show its Stage, the tool that it called last with whether that runs, is done, or failed, how many steps it used of its budget, and the estimated cost so far.
The page "Usage" follows at most every 30 seconds.
What you are writing, an option that you chose, and your place on the page stay when the page updates.
When Omnigrex cannot tell a page what changes, such as during a restart, the page goes on working and catches up by itself; if that takes longer than half a minute, it says so at the top, and you do not have to load it again, which would lose what you are writing.
A plan that you read in full and the form for a new Work Item do not change while they are open.

[Documentation hub](../README.md)

For ordinary agent questions or new direction during active work, see [clarification and steering](clarification.md).
