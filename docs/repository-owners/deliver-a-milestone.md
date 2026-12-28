# Deliver a milestone

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

Two Workflow templates deliver a milestone in vertical slices with no human step except where an agent decides that it needs a human.
In the `milestone` Workflow, a Planner designs the milestone with you, and after you choose `dispatch` a Dispatcher starts each slice as a Work Item of the `slice` Workflow, which plans, writes acceptance tests, implements, passes CI and two reviews, and merges on its own.
When every slice is resolved, the same Planner checks the default branch against the approved design and either accepts the delivery or starts another round of slices for what is missing.

The templates are this repository's own Workflow Definitions, [`.omnigrex/workflows/milestone.yaml`](../../.omnigrex/workflows/milestone.yaml) and [`.omnigrex/workflows/slice.yaml`](../../.omnigrex/workflows/slice.yaml).
Their comments explain each Stage, and the test suite replays a whole milestone on exactly these files.
They are defaults: every variant in [Change the templates](change-milestone-templates.md) is a Definition or Agent Profile change, never a code change.

```mermaid
flowchart TB
  design["Planner designs with you"] -->|you choose dispatch| publish["Omnigrex publishes the plan"]
  publish --> dispatch["Dispatcher starts slices"]
  dispatch --> slices["Slices: plan, tests, code, reviews, merge"]
  slices -->|a slice finished| dispatch
  dispatch -->|every slice resolved| checks["Checks on the default branch"]
  checks --> acceptance["Planner compares the result with the design"]
  acceptance -->|gaps found| publish
  acceptance -->|accepted| done["Milestone completed"]
```

| Page | What it covers |
| --- | --- |
| This page | Set up the templates, and run a milestone |
| [How the milestone templates work](milestone-templates.md) | Every Stage, the Dispatcher, the acceptance, and a redesign around it |
| [Change the milestone templates](change-milestone-templates.md) | Variants to copy |
| [Merge past required approvals](merge-past-required-approvals.md) | The rulesets for a branch that requires approving reviews |

## Before you start

- [Connect the repository](connect-a-repository.md) and [configure its agents](configure-agents.md), as for the [development Workflow](development-workflow.md).
- Run CI on pull requests and on pushes to the default branch: the slices wait for the pull request's checks, and the milestone waits for every check on the default branch after the last slice merged, such as deployment checks that run only there.
- On a default branch that requires approving reviews, give the Developer App the bypass that [Merge past required approvals](merge-past-required-approvals.md) recommends, or every merge hands off to a human.
- The Developer App needs no permission beyond those of the [GitHub Apps guide](../operators/github-apps.md): it already creates Issues, opens and merges pull requests, and writes the plan's branch.
- If a required check lints your Markdown, such as its links, exclude `docs/plans/milestone-*.md` from it, as this repository's link check does, or change the `path` of both publish Stages to a place the check skips.
  Omnigrex publishes the plan verbatim, so a plan that links a file that a slice creates later fails that check on the Side Pull Request, and the publish Stage hands the milestone off; the Planner's instructions ask it to write repository paths in code spans or as full GitHub URLs of existing files, since the plan also appears in the description of the Issue, where GitHub does not resolve relative links, but a check is safer than a promise.

## Copy the Definitions and Agent Profiles

Copy both Definitions to `.omnigrex/workflows/` on your default branch, beside the templates you already use.
They need each other: the `slice` Definition's `started_by` names the `milestone` Workflow, and the `milestone` Definition subscribes to the events that slices send, so validation rejects either one alone, and doctor fails.
Their binding labels are `omnigrex:workflow:milestone` and `omnigrex:workflow:slice`.
[Commands and labels](../users/commands.md) lists their commands and the labels they show.

The Stages run six Agent Profiles of `.omnigrex/team/`:

| Profile | Role | Runs |
| --- | --- | --- |
| [`planner`](../../.omnigrex/team/planner.md) | `PLANNER` | The milestone's `design` and `acceptance`, and each slice's `planning` |
| [`dispatcher`](../../.omnigrex/team/dispatcher.md) | `DISPATCHER` | The milestone's `dispatch` |
| [`atdd`](../../.omnigrex/team/atdd.md) | `DEVELOPER` | Each slice's `atdd` |
| [`developer`](../../.omnigrex/team/developer.md) | `DEVELOPER` | Each slice's `development`, `ci_fix`, `review_fix`, and `resolve_conflict` |
| [`integrity-reviewer`](../../.omnigrex/team/integrity-reviewer.md) | `REVIEWER` | Each slice's `integrity_review` |
| [`correctness-reviewer`](../../.omnigrex/team/correctness-reviewer.md) | `REVIEWER` | Each slice's `correctness_review` |

The `reviewer` Profile stays for the other templates.
All Stages of a Work Item that name one Profile share one Agent Session, so `acceptance` continues the Planner's design session, and `resolve_conflict` continues the Developer's.
The `atdd` Profile runs in an Agent Session of its own, so the acceptance tests come from an agent that does not implement them.
The Dispatcher reads and reports but plans, implements, and reviews nothing, so its Profile runs the Planner's model at a lower thinking level; name any cheaper model that your installation supports.

## Run a milestone

These steps work in the UI and on GitHub: `dispatch` and `redesign` are buttons on the page of the milestone, and the commands `/omnigrex dispatch` and `/omnigrex redesign` on its Issue.

1. Create a Work Item that describes the milestone, and start the Workflow `milestone` on it, or add the label `omnigrex:workflow:milestone` to an Issue.
2. The Planner grills you with its built-in discovery procedure; answer each question round as [Questions and instructions](../users/clarification.md) describes.
3. The plan replaces the description and ends with the approved record: every question by its short reference, your answer quoted verbatim, and the clause it settles.
   Nothing else runs until you choose the next step.
4. For a new design, choose `redesign` with your feedback.
   An edit of the description counts only after a redesign, because `dispatch` publishes the plan as the Planner wrote it.
   To approve the design, choose `dispatch`; the text that you give it reaches the Dispatcher as guidance, such as which slice to start with.
5. Omnigrex publishes the plan verbatim to `docs/plans/milestone-w-<n>.md` through a Side Pull Request, merges it once the default branch's required checks pass on it, and starts the Dispatcher.
6. The Dispatcher starts each slice that can start now as a new Work Item, and reports what it started.
   When the milestone has an Issue, each slice gets one, too, a moment later, as a sub-issue that says "Started from #N".
7. Each slice runs on its own Work Item.
   When a slice asks a question, answer it on the slice's page or Issue; when a slice stops in a Human Handoff, resolve the cause and resume the slice.
   Home lists both under **Needs you**.
   It also lists the milestone while it waits for its slices, because it is idle then, too.
   When its entry shows an update of the Dispatcher and not a new plan, do nothing: neither `dispatch` nor `redesign` is needed, and the milestone goes on by itself.
   The exception is a `redesign` whose plan you did not dispatch yet: it still waits for your `dispatch`, also when a later update of the Dispatcher stands in the entry.
   To drop a slice, the milestone's author, who created it, first says so in a comment on the milestone and then closes the slice; anybody else asks the author.
   The closing wakes the Dispatcher, which reads the comment then, and without the comment the acceptance counts the slice's clauses as gaps.
8. When every slice is resolved, the Planner accepts the delivery, and the accepted plan reaches the default branch through another Side Pull Request, which completes the milestone.

A later `redesign` writes a new plan revision, and your next `dispatch` publishes it and wakes the Dispatcher, unless [an acceptance comes in between](milestone-templates.md#a-redesign-around-the-acceptance); meanwhile the Dispatcher starts slices from the published plan, and every slice keeps reading the plan it was started under, its [Pinned plan](../reference/started-work-items.md#pinned-plans-and-get_plan).
`dispatch` on a completed milestone starts it again from the publish Stage.
Closing the milestone closes none of its slices: they continue, and Omnigrex comments with the slices that stay open.
A milestone without a Linked Issue starts slices without one: labels and comments are skipped, and the plans, the Dispatcher's updates, and the ATDD commits stand in the conversations.

## What Omnigrex does not do

- It never closes a slice when the milestone closes, and the Dispatcher never answers, resumes, or closes a slice.
- It records `depends_on` but starts, holds back, or orders no slice by it, and it does not enforce the Dispatcher's limit of slices in flight.
- Each Profile keeps one Agent Session per Work Item; there is no fresh Agent Session per activation.
- The Planner asks its questions by a built-in discovery procedure, not by a skill of the repository.

[Decision 0102](../decisions/0102-deliver-a-milestone-through-a-dispatcher-and-accept-it-by-its-planner.md) records why the templates work this way.
