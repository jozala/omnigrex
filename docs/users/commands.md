# Commands and labels

[User guide](README.md) · [Documentation hub](../README.md)

This page lists every `/omnigrex` command and every Omnigrex label of the Workflows that this repository ships.
You need them only when you work through GitHub: in the [Omnigrex UI](omnigrex-ui.md) the same things are buttons.
They need [GitHub collaboration](../operators/github-collaboration.md) and a Linked Issue.
A repository with its own Workflow Definitions can have other actions and labels; the [reference of Workflow triggers](../reference/workflow-triggers.md) describes how.

## What you do where

| What you want | In the UI | On GitHub |
| --- | --- | --- |
| Start a Workflow | **New Work Item**, or **Start a Workflow** on its page | Add `omnigrex:workflow:<name>` to the Issue |
| Answer a question | **Send answers** | `/omnigrex answer R7` |
| Correct an answer or instruction | **Amend** | `/omnigrex amend A12` |
| Give an instruction | **Send instruction** | `/omnigrex steer` |
| Say something for later | **Send comment** | An ordinary comment on the Issue or the Pull Request |
| Choose the next step of a Workflow | The button of the action, such as **implement** | `/omnigrex implement` |
| Check CI on the latest Pull Request commit | **check** | `/omnigrex check` |
| Resume, or start again after completion | **Resume** | Add `omnigrex:run` |
| End the work, or undo that | **Close**, **Reopen** | Close or reopen the Issue |
| Give a Review | **Give a Review**, or **Ask for changes**, which GitHub [does not count as an approval](omnigrex-ui.md#give-a-review) | A review on the Pull Request |
| Merge | - | Merge the Pull Request |

## Write a command

A command is the first nonblank line of a new comment, followed on the next lines by any text for it.
You need write permission in the repository; a command from anyone else, or from a GitHub App or a bot, is ignored.
Editing a comment, quoting a command, putting it in code, or writing it on a later line runs nothing, and one comment holds one command.

The command of an action works on the Issue and on the Work Item's Pull Request.
`answer`, `amend`, and `steer` work only on the Issue.
No command runs on a [Side Pull Request](workflow-and-labels.md#side-pull-requests).

When an action lacks the text or the open Pull Request that it needs, Omnigrex says so on the Issue.
After the work completed or stopped, only an action that the Workflow lets start the work again runs; any other is ignored without a comment.

A misspelled command on the Issue, or an action that no Stage declares, gets a comment with the commands and the actions that there are.
On a Pull Request it is ignored.

## Actions of the shipped Workflows

An action runs the Stage that [declares it](../reference/workflow-triggers.md#declared-actions).

| Action | Workflow | What it starts | Details |
| --- | --- | --- | --- |
| `check` | `development`, `planned-development`, `slice` | The `ci` Stage on the latest Pull Request commit, also from Human Handoff or after completion | [Check CI after a human repair](human-handoffs.md#check-ci-after-a-human-repair) |
| `implement` | `planned-development` | The `development` Stage, which implements the plan in the description | [Implement the plan](planning.md#implement-the-plan) |
| `replan` | `planned-development` | The `planning` Stage again, which reads your feedback and writes a new plan | [Give feedback and replan](planning.md#give-feedback-and-replan) |
| `dispatch` | `milestone` | The `publish_plan` Stage, which publishes the milestone plan through a Side Pull Request and merges it, and then the Dispatcher, which starts the slices; the text after the command is guidance for the Dispatcher; it also wakes a completed milestone | [Run a milestone](../repository-owners/deliver-a-milestone.md#run-a-milestone) |
| `redesign` | `milestone` | The `design` Stage again, which reads your feedback and writes a new milestone plan; the next `dispatch` publishes it, unless [an acceptance comes in between](../repository-owners/milestone-templates.md#a-redesign-around-the-acceptance) | [Run a milestone](../repository-owners/deliver-a-milestone.md#run-a-milestone) |

The `planning` Workflow declares no actions.

## Labels you add

| Label | What it does |
| --- | --- |
| `omnigrex:workflow:<name>` | The binding label: starts the Workflow `<name>` on the Issue, such as `omnigrex:workflow:development`, `omnigrex:workflow:planned-development`, `omnigrex:workflow:planning`, `omnigrex:workflow:milestone`, or `omnigrex:workflow:slice` |
| `omnigrex:run` | On the Issue or on the Work Item's Pull Request: resumes a Work Item in Human Handoff, starts a completed one again, or restarts a dormant one |

[How work runs](workflow-and-labels.md#start-work-again) says what each start does.
A Workflow whose `started_by` lists no `human` rejects its binding label with a comment, and so does every Workflow while an Attempt of another one is active.
The `slice` Workflow admits a person's binding label and the milestone's Dispatcher, which starts its slices without that label.

## Labels that Omnigrex shows

The shipped Workflows show the state of a Work Item on its Linked Issue with these labels, their [state indicators](../reference/workflow-definitions.md#state-indicators).
The second column names the state that the UI shows at the same time.

| Label | State in the UI | Shown while | Workflows |
| --- | --- | --- | --- |
| `omnigrex:planning` | Running | The Planner writes a plan, or in the `milestone` Workflow designs the milestone or accepts its delivery | `planned-development`, `planning`, `milestone`, `slice` |
| `omnigrex:developing` | Running | A Developer Stage works, such as `development`, a CI repair, a review fix, or in the `slice` Workflow ATDD or a conflict resolution | `development`, `planned-development`, `slice` |
| `omnigrex:waiting-for-ci` | Running | Omnigrex waits for the checks of the Pull Request, or in the `milestone` Workflow for every check on the default branch; no agent runs | `development`, `planned-development`, `milestone`, `slice` |
| `omnigrex:reviewing` | Running | A Reviewer works | `development`, `planned-development`, `slice` |
| `omnigrex:merging` | Running | The merge Stage merges the approved Pull Request | `slice` |
| `omnigrex:dispatching` | Running | The Dispatcher reads the plan and its slices, starts slices, or reports on them | `milestone` |
| `omnigrex:publishing` | Running | A publish Stage writes the plan into a Side Pull Request and merges it | `milestone` |
| `omnigrex:waiting-for-input` | Waiting for input | An agent waits for your answer; the Stage's label stays beside it | All |
| `omnigrex:plan-ready` | Idle | The plan is in the description, and nothing runs until you choose `implement` or `replan` | `planned-development` |
| `omnigrex:pr-ready` | Completed | The Reviewer approved the current commit | `development`, `planned-development` |
| `omnigrex:needs-human` | Human Handoff | The work stopped, and a person has to take over | All |

These labels only show the state, and are on the Issue only.
Omnigrex removes one that does not match the state, whoever added it, and adds back one that you remove while its state lasts.
