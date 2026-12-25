# Adopt new-Issue planning

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

The planning Workflow lets a Planner write an implementation plan for a Work Item and publish the plan as a new Work Item.
The new one, a [Planned Work Item](../../CONTEXT.md), is what a Developer later implements with the [development Workflow](development-workflow.md); it gets an Issue of its own when the planned one has a Linked Issue.
Planning and implementation are two Workflows on two Work Items: the one you planned never moves, and nothing implements the plan until a human decides to.
To plan and implement on the same Work Item instead, with the plan in its description, [adopt the planned-development Workflow](planning-workflow.md).

The template is this repository's own Workflow Definition, [`.omnigrex/workflows/planning.yaml`](../../.omnigrex/workflows/planning.yaml).
Its comments explain the Stage.

## Copy the Definition

Copy [`.omnigrex/workflows/planning.yaml`](../../.omnigrex/workflows/planning.yaml) to the same path on your default branch, next to `development.yaml`.
The Stage `planning` runs the Agent Profile named `planner`, which must have the Role `PLANNER`; see [Configure Agent Profiles](configure-agents.md).
This repository's [`.omnigrex/team/planner.md`](../../.omnigrex/team/planner.md) suggests the sections of a plan.

The Definition declares `omnigrex:planning` as the Stage's status, and the indicators `omnigrex:needs-human` and `omnigrex:waiting-for-input` as the development Workflow does.

## What the Workflow does

1. A human starts the Workflow `planning` on a Work Item, in the UI or with the label `omnigrex:workflow:planning` on an Issue, which starts the `planning` Stage.
2. The Planner reads the Work Item and its [conversation](../reference/repository-configuration.md#the-conversation-of-a-work-item), investigates the repository, and may ask the humans a question or declare itself blocked.
3. The Planner declares the outcome `planned` with the plan as its [Stage output](../reference/repository-configuration.md#outcome-guidance-and-published-output).
4. The `work_item_create` action creates the new Work Item with the title of the planned one and the plan as its description; no Workflow runs on it.
5. The template's comment on the Linked Issue says how to continue, and the Attempt is COMPLETED; without a Linked Issue the comment is skipped.
6. When the planned Work Item has a Linked Issue, Omnigrex creates one for the new Work Item a moment later through the Developer App, with the labels you configure and a "Planned in #N" line below the plan, and adds it to the planned Issue as a sub-issue, so both link each other.

The planned Work Item stays open with its Issue; Omnigrex never closes it.
Close it yourself when the new one makes it redundant.

## Implement the plan

Read the new Work Item and edit its description if the plan needs a change.
Then start `development` on it, in the UI or with the label `omnigrex:workflow:development` on its Issue.
The UI lists it with the state "Not started" until then.
Its Developer reads the whole plan from the description through the `work_item` input.
The input names the new Work Item as opened by Omnigrex, and the development Workflow's agent Stages name the description of the Work Item as the requirement, also when Omnigrex wrote it, so its agents implement the plan.
A Workflow of your own that you start on a Planned Work Item needs the same instruction, since the Role guidance otherwise treats text that Omnigrex wrote as context.
A Planned Work Item pins no plan: no Dispatcher started it, so its agents' `get_plan` lists only its own plans, and the plan it was created from is its description.

A `work_item_create` action or a label action cannot add a binding label, since Omnigrex ignores the events that it causes, so a Definition that names `omnigrex:workflow:<name>` in the `labels` of a `work_item_create` action or in a label action fails to load.
To create Work Items on which a Workflow starts without a human, use a Dispatcher Stage and [Started Work Items](../reference/repository-configuration.md#started-work-items).

## Change the Definition

`work_item_create` takes the text of the description alone, or an object with these members:

| Member | Contract |
| --- | --- |
| `include_agent_output` | Appends the agent's output to the description, as `github_comment` does: the Stage output as Markdown when the declaration has one, and otherwise its summary, quoted |
| `text` | Optional, 1 to 4096 characters: text of the description before the agent's output |
| `title_prefix` | Optional, 1 to 64 characters: literal text before the planned Work Item's title, such as `"Implement: "`; a title longer than 256 characters is cut there |
| `labels` | Optional: the new Issue's labels; no binding label |
| `include_handoff_cause` | As for `github_comment` |
| `redact` | As for `github_comment`, but `redact: false` keeps the agent's text as written in the Work Item only: the Issue never gets the deployment's credentials |

An action without `text` needs `include_agent_output` or, in `on_handoff`, `include_handoff_cause`.
Nothing waits for GitHub: the new Work Item exists at once, and Omnigrex retries the creation of its Issue and the sub-issue, as [the Issue of a created Work Item](../reference/repository-configuration.md#the-issue-of-a-created-work-item) describes.
The action may stand wherever `github_comment` may, for example in an outcome of kind `done`, where it publishes the summary.
See the [repository configuration reference](../reference/repository-configuration.md#outcome-guidance-and-published-output) for how the output is rendered and when `complete_stage` refuses one that would not fit.
