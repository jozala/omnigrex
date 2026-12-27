# Members of a Workflow Definition

[Reference](README.md) · [Write or change a Workflow](../repository-owners/write-a-workflow.md)

Every member that a file `.omnigrex/workflows/<name>.yaml` may have, with its type, limits, and default.
An unknown member makes the Definition invalid.
[`omnigrex workflow-schema`](commands.md#workflow-schema) writes the same as a JSON Schema, and [Workflow Definitions](workflow-definitions.md) has the rules across members.

## Top level

| Member | Value | Without it |
| --- | --- | --- |
| `version` | `1` | Required |
| `stages` | A map of [Stages](#every-stage) by name; a name has at most 64 lowercase letters, digits, and underscores, and starts with a letter | Required, at least one |
| `started_by` | A list of who may [start the Workflow](started-work-items.md): `human`, or `{workflow: <name>, max_per_source: 1..1000}` for the Dispatchers of another Workflow | Only people |
| `states` | [Indicators](workflow-definitions.md#state-indicators) for `completed`, `human_handoff`, `waiting_for_input`, and `idle` | The state shows nothing on the Issue |
| `on_handoff` | [Actions](#actions) that run once when an Attempt moves to Human Handoff | Nothing |
| `on_cancel` | Actions that run once when closing the Work Item, or a merge, cancels an active Attempt | Nothing |
| `close_on_merge` | `true` or `false`: whether Omnigrex closes the Work Item [after its Change Proposal was merged](merge-stage.md#closing-after-a-merge) | `true` |

## Every Stage

| Member | Value | Without it |
| --- | --- | --- |
| `kind` | `agent`, `github_checks`, `github_merge`, or `repository_publish` | `agent` |
| `triggers` | A list of [triggers](#triggers) that start the Stage | Required, at least one |
| `outcomes` | A map of outcomes by name; the kind of the Stage says which | Required |
| `status` | An [indicator](workflow-definitions.md#state-indicators), such as `{github_label: work:reviewing}`, shown while the Stage is active | Nothing |
| `on_start` | [Actions](#actions) that run when the Stage starts | Nothing |

## Agent Stages

These members are for `kind: agent` only.

| Member | Value | Without it |
| --- | --- | --- |
| `profile` | The `name` of an [Agent Profile](repository-configuration.md#agent-profiles) | Required |
| `instructions` | Up to 16,384 characters | The agent gets only the guidance of its Role and Profile |
| `inputs` | A list of [inputs](stage-inputs.md): `work_item`, `change_proposal`, `event`, `comment`, `review`, or `{literal: <text>}` | The prompt has no inputs |
| `max_activations_per_attempt` | 1 to 1000 | 1 |
| `on_limit_exhausted` | [Actions](#actions) that run once when that budget refuses a start; an `omnigrex_event` [starts another Stage](workflow-triggers.md#routing-an-exhausted-budget) instead of the Human Handoff | Human Handoff |

An input is a name, or an object with options, such as `{comment: {prefix: "The maintainer asks:", optional: true}}`:

| Member | Value | Without it |
| --- | --- | --- |
| `prefix` | 1 to 4000 characters that introduce the input | Nothing |
| `optional` | `true` or `false`; not for a literal | `false`: every trigger of the Stage has to supply the input |
| `literal` | 1 to 4000 characters of fixed text | |

An outcome of an agent Stage has these members:

| Member | Value | Without it |
| --- | --- | --- |
| `kind` | `change_proposal_published`, `review_approved`, `review_changes_requested`, `plan_published`, `done`, `needs_human_input`, or `blocked`; [the Role decides which](workflow-outcomes-and-actions.md) | Required |
| `description` | 1 to 1000 characters that tell the agent when to declare it | The agent sees only the name and the kind |
| `actions` | [Actions](#actions) that run in order after the outcome | Nothing |
| `ends_attempt` | `true` completes the Attempt | `false` |

## Stages that Omnigrex runs itself

Their outcomes have fixed names, and take only `actions` and `ends_attempt`.
A `deadline` or grace is written in hours, minutes, and seconds, such as `90s`, `60m`, or `1h30m`.

| Kind | Member | Value |
| --- | --- | --- |
| [`github_checks`](ci-gate.md) | `checks` | Required: `required`, `all` with `on: default_branch`, or a list of checks with `name` of up to 256 characters, and optionally `app_id` and `source`, which is `check` or `status` |
| | `deadline` | Required: 1 second to 2 hours, or to 6 hours with `on: default_branch` |
| | `on` | `default_branch` evaluates the default branch instead of the Change Proposal |
| | `registration_grace` | How long to wait for checks to appear, shorter than `deadline`, 1 minute without it; only with `checks: required` or `all` |
| | `outcomes` | `passed` and `failed`, required, and `timed_out`; without the last one, a timeout is a Human Handoff |
| [`github_merge`](merge-stage.md) | `method` | Required: `merge`, `squash`, or `rebase` |
| | `deadline` | Required: 1 second to 2 hours |
| | `outcomes` | `merged` and `conflicted`, both required |
| [`repository_publish`](publish-stage.md) | `document` | Required: `plan` or `pinned_plan` |
| | `path` | Required: the file, up to 1024 characters, with the placeholders `{work_item}`, `{source_work_item}`, and `{revision}` |
| | `message` | Required: commit message and title, up to 1024 characters, with the same placeholders |
| | `merge` | `{method, deadline}` merges the Side Pull Request; without it, the Stage only opens or updates it |
| | `outcomes` | `published`, required |

## Triggers

A trigger has exactly one of the first five members; [Workflow triggers](workflow-triggers.md) explains when each fires.

| Member | Value | Goes with |
| --- | --- | --- |
| `omnigrex_event` | An [event name](#names) | |
| `github_label` | A label of 1 to 50 characters | |
| `omnigrex_action` | A name of up to 32 lowercase letters, digits, and inner hyphens | |
| `review` | `approved` or `changes_requested` | |
| `github_push` | `change_proposal` | |
| `from` | `started`: the event comes from a Started Work Item | `omnigrex_event` |
| `description` | 1 to 300 characters, required | `omnigrex_action` |
| `input` | `none`, `optional`, the default, or `required` | `omnigrex_action` |
| `on` | `issue`, the default, or `change_proposal` | `github_label` |
| `actor` | `write`, the default, `maintain`, or `admin` | `github_label`, `review`, and `github_push` |
| `reactivates` | `true`, `false`, the default, or a list of `completed` and `human_handoff` | Every trigger but `omnigrex_event` |

## Actions

An action has exactly one of these members, and the options that the last column names.

| Member | Value | Options |
| --- | --- | --- |
| `omnigrex_event` | An [event name](#names) | `redact`, and `to: source` for the Source Work Item |
| `github_label_add`, `github_label_remove` | A label of 1 to 50 characters | `on`, `ignore_failure` |
| `github_comment` | A text of 1 to 4096 characters, or an object with `text` | `on`, `ignore_failure` |
| `work_item_description_update` | A text, or an object that writes something | `ignore_failure` |
| `work_item_create` | A text, or an object that writes something, also with `title_prefix`, 1 to 64 characters, and `labels` | `ignore_failure` |

`on` is `issue`, the default, or `change_proposal`.
With `ignore_failure: true`, an action that fails for good does not stop the work.

The object of a comment, a description, or a new Work Item takes `text`, `include_agent_output`, `include_handoff_cause`, and `redact`, which [Outcomes, actions, and published output](workflow-outcomes-and-actions.md) explains.
`redact` is `true` by default: the agent's text goes out without the credentials of the deployment.

## Names

| Name | Rule |
| --- | --- |
| Workflow | Up to 32 characters: lowercase words of letters and digits, joined by hyphens, starting with a letter |
| Stage, outcome | Up to 64 characters: lowercase letters, digits, and underscores, starting with a letter |
| Event | Up to 128 characters: at least two lowercase words of letters, digits, and underscores, joined by dots, such as `ci.failed` |
| Action of people | Up to 32 characters: lowercase letters, digits, and inner hyphens, starting with a letter; not `answer`, `amend`, or `steer` |

A file has at most 64 KiB.
