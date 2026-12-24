# Commands and labels

[User guide](README.md) · [Documentation hub](../README.md)

This page lists every `/omnigrex` command and every Omnigrex label that you use on GitHub, with the Workflow templates that this repository ships.
The other guides link here instead of repeating the list; follow the links for the details of each one.
A repository with its own Workflow Definitions may define other actions and show other labels: the [repository configuration reference](../reference/repository-configuration.md#workflow-triggers) describes how.

## Write a command

A command is the first nonblank line of a new comment on the Work Item's Issue, or for an action also on its pull request: `/omnigrex <name>`, followed on the next lines by any text for the command.
You need repository write permission or higher; a command from anyone else, or from a GitHub App or a bot, is ignored.
Editing a comment, quoting a command, putting it in code, or writing it on a later line runs nothing, and one comment holds one command.

The command of an action works the same on the Issue and on the Work Item's pull request, while the collaboration commands are ignored on a pull request.
When the text that an action requires or the open pull request that it works on is missing, Omnigrex explains on the Issue why the action did not run.
After the work completed or moved to Human Handoff, only an action that the Workflow lets start the work again runs, and the command of any other action is ignored without a comment.
To resume a Human Handoff, add `omnigrex:run`, as [Human handoffs](human-handoffs.md) describes.
A Side Pull Request, which a [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages) opens, is never the Change Proposal, so no command runs on it; use the Issue.

## Collaboration commands

Every Workflow has these built-in commands, which talk to the agents while an Attempt is active.

| Command | What it does | Details |
| --- | --- | --- |
| `/omnigrex answer R7` | Answers the agent's question round `R7`, completely or in part; the answer continues the waiting Stage | [Submit an answer](clarification.md#submit-a-complete-or-partial-answer) |
| `/omnigrex amend A12` | Corrects your accepted input `A12` | [Amend accepted content](clarification.md#amend-accepted-content) |
| `/omnigrex steer` | Gives the agent of the active Stage new direction without a pending question | [Steer without a pending question](clarification.md#steer-without-a-pending-question) |

The command reference describes their [exact rules](../reference/commands.md#work-item-collaboration-commands).

## Actions of the shipped templates

The command of an action runs the Stage of the Work Item's Workflow that [declares the action](../reference/repository-configuration.md#declared-actions).

| Command | Workflow | What it starts | Details |
| --- | --- | --- | --- |
| `/omnigrex implement` | `planned-development` | The `development` Stage, which implements the plan in the description | [Implement the plan](planning.md#implement-the-plan) |
| `/omnigrex replan` | `planned-development` | The `planning` Stage again, which reads your feedback and writes a new plan | [Give feedback and replan](planning.md#give-feedback-and-replan) |
| `/omnigrex dispatch` | `milestone` | The `publish_plan` Stage, which publishes the milestone plan through a Side Pull Request and merges it, and then the Dispatcher, which starts the slices; the text after the command is guidance for the Dispatcher; it also wakes a completed milestone | [Run a milestone](../repository-owners/deliver-a-milestone.md#run-a-milestone) |
| `/omnigrex redesign` | `milestone` | The `design` Stage again, which reads your feedback and writes a new milestone plan; the next `/omnigrex dispatch` publishes it, unless [an acceptance comes in between](../repository-owners/deliver-a-milestone.md#a-redesign-around-the-acceptance) | [Run a milestone](../repository-owners/deliver-a-milestone.md#run-a-milestone) |

The `development`, `planning`, and `slice` templates declare no actions.

## Commands that no Stage runs

Any other `/omnigrex` command line on the Issue, such as a misspelled one or an action that no Stage declares, gets feedback that names the collaboration commands and lists every declared action of the Work Item's Workflow with the Stage it runs and its description.
On a pull request, such a command is ignored without feedback.

## Labels you add

| Label | What it does | Details |
| --- | --- | --- |
| `omnigrex:workflow:<name>` | Binding label: starts the Workflow `<name>` on the Issue, such as `omnigrex:workflow:development`, `omnigrex:workflow:planned-development`, `omnigrex:workflow:planning`, `omnigrex:workflow:milestone`, or `omnigrex:workflow:slice` | [Start or resume work](workflow-and-labels.md#start-or-resume-work) |
| `omnigrex:run` | Resumes a Work Item in Human Handoff, starts a new Attempt of a completed one, or restarts a dormant one; on the Issue or on the Work Item's Change Proposal | [Human handoffs](human-handoffs.md) |

A Workflow whose `started_by` lists no `human` rejects its binding label with a comment, and so does every Workflow while an Attempt of another one is active.
The `slice` template admits both a human's binding label and the milestone's Dispatcher, which starts its slices without that label.

## Labels that Omnigrex shows

The shipped templates show the Work Item's state on its Linked Issue with these labels, their [state indicators](../reference/repository-configuration.md#state-indicators).

| Label | Shown while | Workflows |
| --- | --- | --- |
| `omnigrex:planning` | The Planner writes a plan, or in the `milestone` template designs the milestone or accepts its delivery | `planned-development`, `planning`, `milestone`, `slice` |
| `omnigrex:developing` | A Developer Stage works, such as `development`, a CI repair, a review fix, or in the `slice` template ATDD or a conflict resolution | `development`, `planned-development`, `slice` |
| `omnigrex:waiting-for-ci` | A CI gate waits for the checks of the pull request, or in the `milestone` template for every check on the default branch; no agent runs | `development`, `planned-development`, `milestone`, `slice` |
| `omnigrex:reviewing` | A Reviewer works | `development`, `planned-development`, `slice` |
| `omnigrex:merging` | The merge Stage merges the approved pull request | `slice` |
| `omnigrex:dispatching` | The Dispatcher reads the plan and its slices, starts slices, or reports on them | `milestone` |
| `omnigrex:publishing` | A publish Stage writes the plan into a Side Pull Request and merges it | `milestone` |
| `omnigrex:waiting-for-input` | An agent waits for your answer to its question | Every template |
| `omnigrex:plan-ready` | The plan is in the description, and nothing runs until you comment `/omnigrex implement` or `/omnigrex replan` | `planned-development` |
| `omnigrex:pr-ready` | The Attempt completed: the Reviewer approved the current head | `development`, `planned-development` |
| `omnigrex:needs-human` | Autonomous progress stopped in a Human Handoff | Every template |

Omnigrex shows every label on the Issue only, not on the pull request.
These labels are observations, not commands: Omnigrex removes one that does not match the Work Item's state, whoever added it, and adds back one that you remove while its state lasts.
The legacy planning label `omnigrex:plan` does nothing, and no Workflow may use it.
