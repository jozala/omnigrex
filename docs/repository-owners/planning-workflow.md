# Adopt the planned-development Workflow

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

The planned-development Workflow plans and implements on the same Work Item.
A Planner investigates it and writes an implementation plan, which replaces its description, and a human authorizes the implementation with the action `implement` or asks for a new plan with `replan`.
The implementation then runs as in the [development Workflow](development-workflow.md).
In the UI the two are buttons, and on a Linked Issue they are the commands `/omnigrex implement` and `/omnigrex replan`.
The [planning guide](../users/planning.md) describes it for the people who work with it.
To publish the plan as a new Work Item instead, on which a human then starts the development Workflow, [adopt new-Issue planning](new-issue-planning.md).

The template is this repository's own Workflow Definition, [`.omnigrex/workflows/planned-development.yaml`](../../.omnigrex/workflows/planned-development.yaml).
Its comments explain each Stage, and the test suite replays its flow on exactly that file.

## Copy the Definition

Copy [`.omnigrex/workflows/planned-development.yaml`](../../.omnigrex/workflows/planned-development.yaml) to the same path on your default branch, beside or instead of `development.yaml`.
Its binding label is `omnigrex:workflow:planned-development`.
A changed copy must still pass the schema that [`omnigrex workflow-schema`](../reference/commands.md#workflow-schema) writes.

The Definition declares the development Workflow's labels as its [state indicators](../reference/repository-configuration.md#state-indicators), and two more: `omnigrex:planning`, the status of the `planning` Stage, and `omnigrex:plan-ready`, the indicator of the `idle` state, which shows while the plan waits for a human's decision.
Without a Linked Issue nobody sees these labels, and the UI shows the states Running and Idle instead.

## Provide the Agent Profiles

The Stage `planning` runs the Agent Profile named `planner`, which must have the Role `PLANNER`.
The other Stages run `developer` and `reviewer`, as in the [development Workflow](development-workflow.md#provide-the-agent-profiles).
The Planner's Profile shapes the plan: this repository's [`.omnigrex/team/planner.md`](../../.omnigrex/team/planner.md) suggests sections such as requirements, approach, assumptions, and acceptance criteria; see [Configure Agent Profiles](configure-agents.md).

## What the Workflow does

| Stage | Runs | Starts when | Budget per Attempt |
| --- | --- | --- | --- |
| `planning` | `planner` | The Attempt starts, or a human chooses `replan` | 5 |
| `development` | `developer` | A human chooses `implement` | 1 |
| `ci`, `ci_fix`, `review`, `review_fix` | As in the [development Workflow](development-workflow.md#what-the-workflow-does) | As there | As there |

The `planning` Stage's `planned` outcome, of kind `plan_published`, carries the plan as its [Stage output](../reference/repository-configuration.md#outcome-guidance-and-published-output).
Its first action, `work_item_description_update` with `include_agent_output: true`, replaces the Work Item's description with the plan, and its second, a `github_comment`, says that the plan is in the description and how to continue on GitHub; a Work Item without a Linked Issue skips it.
The outcome neither emits an event nor ends the Attempt, so the Attempt is idle until a human chooses.
The Planner can also ask the humans a question and continue with the answer, or declare itself blocked, which moves the Work Item to Human Handoff with its reason.

`/omnigrex implement` and `/omnigrex replan` run the [declared actions](../reference/repository-configuration.md#declared-actions) `implement` and `replan`, on the Issue or on the Work Item's Change Proposal, and only a human with repository write permission or higher can run them there; the buttons of the UI run the same actions for everybody who may sign in.
A person who requests changes starts `review_fix`, as in the [development Workflow](development-workflow.md#when-a-person-requests-changes).

An action waits in the queue while another Stage runs: `/omnigrex implement` during planning implements the plan once it is published, and a `/omnigrex replan` after implementation started runs between Stages and updates the plan that later Stages read, without interrupting the Developer.
Omnigrex does not enforce when a replan may run, so tell your people to replan only before `/omnigrex implement`.
After a `/omnigrex replan` followed by `/omnigrex implement`, the Developer implements a plan that nobody read first.
`development` may run once per Attempt, so a second `/omnigrex implement` after it started, such as one that follows the continue comment of a late replan, finds its budget used up and moves the Work Item to Human Handoff with the cause `LIMIT_EXHAUSTED`, interrupting the Stage that runs.
The button `implement` stays available in the UI meanwhile, and the page says beside it what a second time does.
The continue comment therefore invites `/omnigrex implement` only while the implementation has not started.
The fifth plan of an Attempt uses up the `planning` budget, and the next `/omnigrex replan` moves the Work Item to Human Handoff; change `max_activations_per_attempt` of `planning` to allow more or fewer replans.

The `development` Stage takes the `work_item` input, so its prompt quotes the description with the plan.
The `work_item` input says that Omnigrex last wrote the description, so the agents' built-in guidance treats the plan as context unless the Stage instructions name it as the requirement; the `development` instructions do: the plan that Omnigrex published in the description of the Work Item is the requirement together with what humans wrote in the conversation, and, if no plan was published there, the description as the Work Item's opener wrote it takes its place.
Keep that rule, or one like it, when you change the instructions.
The `ci_fix`, `review`, and `review_fix` Stages are those of `development.yaml`, whose instructions name the description of the Work Item as the requirement also when Omnigrex wrote it, so their agents read the current plan as the requirement, together with what humans wrote in the conversation.

## The description

Each plan replaces the whole description of the Work Item, with no header, and its Linked Issue follows a moment later.
A human edit made while the Planner works is overwritten by the next plan; Omnigrex keeps every earlier description as a revision with its author, and GitHub in its edit history.
The author of the current description is whoever last changed it, so agents read a plan that a human edited as that human's description, and a replan reads it too.
The plan renders as Markdown as a Stage output comment does: a mention stays live only for the Issue's human participants, `/omnigrex` lines are escaped, and HTML comments are removed; see [outcome guidance and published output](../reference/repository-configuration.md#outcome-guidance-and-published-output).
`complete_stage` refuses a plan that would not fit in the description, so the Planner shortens it; a plan is never cut.

Nothing waits for GitHub: the Work Item has the plan at once, and the writing of the Issue is retried like all [mirroring](../reference/repository-configuration.md#mirroring-to-the-linked-issue).
While GitHub fails, the continue comment may stand on the Issue before the plan does, and `/omnigrex implement` starts the Developer with the plan all the same.
A write that Omnigrex gives up shows as a failure on the Work Item, not as a Human Handoff, and only a new title or description, closing or reopening the Work Item in Omnigrex, or its closing after a merge writes the plan then; closing or reopening the Issue on GitHub does not.

The action needs no GitHub App permission beyond those of the [GitHub Apps guide](../operators/github-apps.md): the Developer App already has Issues read and write, with which it labels and comments on Issues and edits their descriptions.

## Let the plan start the implementation

The template keeps a human gate.
To start the implementation as soon as the plan is published, give the `planned` outcome an `omnigrex_event` action instead of the continue comment, and let `development` start on that event instead of the command:

```yaml
stages:
  planning:
    # ...
    outcomes:
      planned:
        kind: plan_published
        actions:
          - work_item_description_update: {include_agent_output: true}
          - omnigrex_event: plan.published
  development:
    # ...
    triggers:
      - omnigrex_event: plan.published
```

The Attempt is then never idle: `development` starts as soon as the first plan is published and uses its budget of one activation per Attempt.
A later `/omnigrex replan` still runs `planning` and its new plan replaces the description, but the outcome's `plan.published` event is refused, since `development` has used up its budget, and the Work Item moves to Human Handoff with the cause `LIMIT_EXHAUSTED`.
If each new plan should start the implementation again, raise `max_activations_per_attempt` of `development`.
If a replan after the implementation started should only inform the later Stages, keep the template's human gate, whose plan outcome emits no event.

## Keep the plan in a comment

To keep the description as the human wrote it, publish the plan as a comment instead.
Replace the description update and the continue comment with one `github_comment` that appends the plan.
The description then holds the request and never the plan, so change also every instruction that takes the description for the plan, those of `planning`, `development`, `ci_fix`, `review`, and `review_fix`, and point it at the plan that `get_plan` returns:

```yaml
stages:
  planning:
    instructions: >-
      Investigate the Work Item and write an implementation plan.
      Its description holds the request.
      After an earlier plan, which get_plan returns, what humans wrote in the
      conversation since then is the feedback to address.
      Your plan replaces the earlier one, so carry over what still holds.
    # ...
    outcomes:
      planned:
        kind: plan_published
        description: Declare when your output is the complete plan.
        actions:
          - github_comment:
              text: >-
                The plan is below.
                If the implementation has not started yet, run the action
                implement in Omnigrex or, on the Issue, comment /omnigrex
                implement to start it.
                For a new plan, write your feedback and run the action replan,
                or comment /omnigrex replan.
              include_agent_output: true
  development:
    profile: developer
    instructions: Implement the plan that get_plan returns, which is the requirement together with what humans wrote in the conversation, and open one Change Proposal.
    # ...
```

In `ci_fix`, `review`, and `review_fix`, replace the last sentence of the instructions, which names the description as the requirement, with this one:

```text
The requirement is the plan that get_plan returns, together with what humans wrote in the Work Item's conversation.
```

Otherwise the Reviewer judges the change against the request in the description instead of the plan.

The comment is for the people on the Linked Issue; a Work Item without one skips it.
The `work_item` input names the plan revision without its text, whatever its length, and the Developer reads it with `get_plan`.
