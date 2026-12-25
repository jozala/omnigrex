# Use Omnigrex

Use this guide when your repository is connected and you want agents to do work in it.
You do not need deployment access or provider credentials.

You work in the Omnigrex UI, a website of your installation: you describe the work, start it, answer the agents, and follow what they do.
The code stays on GitHub, where you read the Pull Request and merge it.
Where your operator keeps [GitHub collaboration](../operators/github-collaboration.md) on, you can also do most of it through a GitHub Issue, with labels and comments.
An installation can offer one of the two ways or both; ask your operator for the address of the UI.

## Start here

1. [Your first Work Item](first-work-item.md): from an empty overview to a merged Pull Request.
2. [The Omnigrex UI](omnigrex-ui.md): the overview, the inbox, the page of a Work Item, usage and cost, and working from a phone.
3. [Questions and instructions](clarification.md): answer an agent, correct an answer, and change the direction of running work.
4. [Human handoffs](human-handoffs.md): find out why work stopped, and resume it.
5. [Planning](planning.md): let a Planner write a plan, give feedback, and start the implementation.
6. [How work runs](workflow-and-labels.md): starting again, retries, new commits, closing, reopening, and merging.
7. [Commands and labels](commands.md): every `/omnigrex` command and Omnigrex label for work through GitHub.

If the repository is not ready, ask its owner to follow [Connect a repository](../repository-owners/connect-a-repository.md).

## What you supervise

Omnigrex keeps a **Work Item** for each piece of work, with a reference such as `W-12`.
Its **Workflow** says which agents work on it and in which order; the repository defines its Workflows.
In the [development Workflow](../repository-owners/development-workflow.md), which these guides follow, a Developer writes the change, checks run, and a Reviewer reviews it.
A Workflow that [plans first](planning.md) also runs a Planner.
The agents publish one **Change Proposal** for the Work Item, which is a Pull Request on GitHub.

A Work Item can have a **Linked Issue** on GitHub, and needs none.
With one, the two [mirror each other](../reference/repository-configuration.md#mirroring-to-the-linked-issue): the title, the description, whether they are closed, and what people and agents say.

You remain responsible for the result: read the Pull Request and decide whether to merge it.
Only a Workflow with a [merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages) merges what the Reviewer approved by itself.

A repository that adopted [milestone delivery](../repository-owners/deliver-a-milestone.md) lets a Planner design a milestone with you and a Dispatcher deliver it in slices, each a Work Item of its own.

[Documentation hub](../README.md)
