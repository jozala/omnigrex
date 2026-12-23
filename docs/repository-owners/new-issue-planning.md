# Adopt new-Issue planning

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

The planning Workflow lets a Planner turn an Issue into an implementation plan and publish the plan as a new Issue.
The new Issue, a [Planned Issue](../../CONTEXT.md), is what a Developer later implements with the [development Workflow](development-workflow.md).
Planning and implementation are two Workflows on two Issues: the Issue you planned never moves, and nothing implements the plan until a human decides to.
To plan and implement on the same Issue instead, with the plan in its description, [adopt the planned-development Workflow](planning-workflow.md).

The template is this repository's own Workflow Definition, [`.omnigrex/workflows/planning.yaml`](../../.omnigrex/workflows/planning.yaml).
Its comments explain the Stage.

## Copy the Definition

Copy [`.omnigrex/workflows/planning.yaml`](../../.omnigrex/workflows/planning.yaml) to the same path on your default branch, next to `development.yaml`.
The Stage `planning` runs the Agent Profile named `planner`, which must have the Role `PLANNER`; see [Configure Agent Profiles](configure-agents.md).
This repository's [`.omnigrex/team/planner.md`](../../.omnigrex/team/planner.md) suggests the sections of a plan.

The Definition declares `omnigrex:planning` as the Stage's status, and the indicators `omnigrex:needs-human` and `omnigrex:waiting-for-input` as the development Workflow does.

## What the Workflow does

1. A human adds the label `omnigrex:workflow:planning` to an Issue, which starts the `planning` Stage.
2. The Planner reads the Work Item and its [conversation](../reference/repository-configuration.md#the-conversation-of-a-work-item), investigates the repository, and may ask the humans of the Issue a question or declare itself blocked.
3. The Planner declares the outcome `planned` with the plan as its [Stage output](../reference/repository-configuration.md#outcome-guidance-and-published-output).
4. The `github_issue_create` action creates the new Issue through the Developer App: the planned Issue's title, a body that starts with a "Planned in #N" line followed by the plan, and the labels you configure.
5. Omnigrex comments on the planned Issue with a link to the new Issue, and the template's comment says how to continue; the Attempt is COMPLETED.

The planned Issue stays open; Omnigrex never closes it.
Close it yourself when the new Issue makes it redundant.

## Implement the plan

Read the new Issue and edit its body if the plan needs a change.
Then add the label `omnigrex:workflow:development` to the new Issue; you need at least repository write permission.
The development Workflow starts on the new Issue, and its Developer reads the whole plan from the Issue body through the `work_item` input.
The input names the new Issue as opened by Omnigrex, and the development Workflow's agent Stages name the Issue description as the requirement, also when Omnigrex wrote it, so its agents implement the plan.
A Workflow of your own that you bind to a Planned Issue needs the same instruction, since the Role guidance otherwise treats text that Omnigrex wrote as context.
A Planned Issue pins no plan: no Dispatcher started it, so its agents' `get_plan` lists only the plans of its own Work Item, and the plan it was created from travels in its body.

A `github_issue_create` action or a label action cannot add a binding label, since Omnigrex ignores the events that it causes, so a Definition that names `omnigrex:workflow:<name>` in the `labels` of a `github_issue_create` action or in a label action fails to load.
To create Issues that start a Workflow without a human's label, use a Dispatcher Stage and [Started Work Items](../reference/repository-configuration.md#started-work-items), which Omnigrex binds directly.

## Change the Definition

`github_issue_create` takes its body text alone, or an object with these members:

| Member | Contract |
| --- | --- |
| `include_agent_output` | Appends the agent's output to the body, as `github_comment` does: the Stage output as Markdown when the declaration has one, and otherwise its summary, quoted |
| `text` | Optional, 1 to 4096 characters: text of the body before the agent's output |
| `title_prefix` | Optional, 1 to 64 characters: literal text before the planned Issue's title, such as `"Implement: "`; a title longer than GitHub's 256 characters is cut there |
| `labels` | Optional: the new Issue's labels; no binding label |
| `include_handoff_cause`, `redact` | As for `github_comment` |

An action without `text` needs `include_agent_output` or, in `on_handoff`, `include_handoff_cause`.
The body holds the "Planned in #N" line, then the `text`, then what the action appends, and the hidden Omnigrex marker of the action.
A retry after a failure finds the Issue that an earlier try created, by that marker and the Developer App as its author, so a lost response does not create a second Issue or a second link.
Deleting or transferring the created Issue, or removing its marker, before a retry can lead to a second Issue.
A retry looks back to the action's first try less one hour, so a coordinator clock more than an hour ahead of GitHub's can lead to a second Issue too.
The action may stand wherever `github_comment` may, for example in an outcome of kind `done`, where it publishes the summary.
See the [repository configuration reference](../reference/repository-configuration.md#outcome-guidance-and-published-output) for how the output is rendered and when `complete_stage` refuses one that would not fit.
