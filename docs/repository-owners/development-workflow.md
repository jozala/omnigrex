# Adopt the development Workflow

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

The development Workflow gives a repository the behavior of the legacy code-defined Workflow.
A Developer implements the Work Item and opens a Change Proposal, a CI gate waits for its checks and lets the Developer repair failures, and a Reviewer approves it or requests changes that the Developer addresses.
Agents can ask the humans a question, a stuck Work Item moves to Human Handoff, and closing the Work Item stops the work.
A person merges the approved Change Proposal, which [closes the Work Item](../users/workflow-and-labels.md#after-a-merge).

The template is this repository's own Workflow Definition, [`.omnigrex/workflows/development.yaml`](../../.omnigrex/workflows/development.yaml).
Its comments explain each Stage.
The test suite replays every legacy scenario on exactly that file and compares the result with the legacy coordinator's recording, so a copy of it behaves as the legacy Workflow did, apart from the reviewed differences of the [divergence map](../../internal/scenario/testdata/baseline/DIVERGENCES.md).

## Copy the Definition

Copy [`.omnigrex/workflows/development.yaml`](../../.omnigrex/workflows/development.yaml) to the same path on your default branch.

The Definition declares the legacy labels as its [state indicators](../reference/repository-configuration.md#state-indicators): `omnigrex:pr-ready` for a completed Attempt, `omnigrex:needs-human` for a Human Handoff, `omnigrex:waiting-for-input` while an agent waits for an answer, and the status labels `omnigrex:developing` of the three Developer Stages, `omnigrex:waiting-for-ci` of the `ci` Stage, and `omnigrex:reviewing` of the `review` Stage.
Change or remove an indicator to show other labels, or none.
They show only on a [Linked Issue](README.md#what-people-see-of-your-workflow); the UI shows the state of every Work Item without them.
A repository that still holds the `.omnigrex/github.yaml` file of an earlier version can delete it: Omnigrex ignores it, and doctor says so.

A changed copy must still pass the schema that [`omnigrex workflow-schema`](../reference/commands.md#workflow-schema) writes.
An invalid Definition starts nothing: the UI offers no Workflow of the repository and says why, and on an Issue Omnigrex removes the binding label and explains why in a comment.

## Provide the Agent Profiles

The Stages `development`, `ci_fix`, and `review_fix` run the Agent Profile named `developer`, which must have the Role `DEVELOPER`.
The Stage `review` runs the Agent Profile named `reviewer`, which must have the Role `REVIEWER`.
A Stage names a Profile by its `name` field, not by its file name; see [Configure Agent Profiles](configure-agents.md).
If your Profiles have other names, change the `profile` of each Stage.
The three Developer Stages share one Profile, so they continue one Agent Session: the Developer that repairs CI or addresses a review remembers the work it did.

## Start work

People choose the Workflow when they [create a Work Item](../users/first-work-item.md#1-create-the-work-item), or add its binding label to an Issue.
The file name is the Workflow name: a copy saved as `.omnigrex/workflows/<name>.yaml` is `<name>` in the UI, and its binding label is `omnigrex:workflow:<name>`.
After a Human Handoff, they [resume the work](../users/human-handoffs.md#resume-the-work).

## What the Workflow does

| Stage | Runs | Starts when | Budget per Attempt |
| --- | --- | --- | --- |
| `development` | `developer` | The Attempt starts | 1 |
| `ci` | No Turn: the coordinator polls the checks | `development`, `ci_fix`, or `review_fix` published the Change Proposal, or a human pushed to it | None |
| `ci_fix` | `developer` | `ci` failed | 3 |
| `review` | `reviewer` | `ci` passed | 3 |
| `review_fix` | `developer` | `review` requested changes, or [a person did](#when-a-person-requests-changes) | 2 |

An approving review completes the Attempt.
The `ci` Stage selects the checks that branch protection or rulesets require on the base branch, or every observed check when none is required, and hands the Work Item off when they have not finished after 2 hours.
To gate on named checks instead, replace `checks: required` with a list; see [CI gate](../reference/repository-configuration.md#ci-gate-github_checks-stages).

Every agent Stage has a `needs_input` outcome, so its agent can ask the humans a question and continue with the answer; see [clarification](../users/clarification.md).
Every agent Stage also has a `blocked` outcome, which moves the Work Item to Human Handoff with the agent's reason.
Every outcome of an agent Stage has a `description` that tells the agent when to declare it; the agent's prompt lists each outcome with its description, so adapt the descriptions when you change what a Stage does.
Every agent Stage takes the `work_item` input, so its prompt quotes the Work Item's title, its whole description, and its [conversation](../reference/repository-configuration.md#the-conversation-of-a-work-item), the newest entries that fit a bound, each attributed as written by a human, an agent, Omnigrex, or a bot; the Stages after `development` also take the Change Proposal and the event that activated them, such as the failing checks or the review's summary, and `review_fix` takes a person's Review.
Every agent Stage's instructions name the description of the Work Item as the requirement, together with what humans wrote in its conversation, also when Omnigrex wrote the description, such as a plan that a [planning Workflow](planning-workflow.md) published, since the agents' built-in guidance otherwise treats Omnigrex-authored text as context.
The `ci_fix`, `review`, and `review_fix` instructions carry the repair and fix-loop guidance: a CI repair reads the failing checks' diagnostics and keeps earlier review findings addressed, a review of a changed head checks the earlier findings again, and a fix addresses every finding and says in its summary what changed since the review.
The Developer's and the Reviewer's own guidance, which Omnigrex adds to every Stage they run, requires a fresh mergeability check against the default branch before a Change Proposal is declared published or approved; see [Stage inputs](../reference/repository-configuration.md#stage-inputs) for what a Stage's prompt can carry.
Omnigrex tells of every Human Handoff itself, in the UI and on the Linked Issue, so the Workflow needs no `on_handoff` comment for it.
The notice says how to resume, explains why the work stopped, quotes the detail, and for a `blocked` outcome shows the agent's reason, without the deployment's credentials; see [mirroring to the Linked Issue](../reference/repository-configuration.md#mirroring-to-the-linked-issue).
Add a `github_comment` to `on_handoff` only to say something beside the notice, such as whom to ask in your team.

A human push to the Change Proposal starts `ci` on the new head, and then `review` again, so an approval never stands for a head it did not see.
Omnigrex sees pushes only when the Developer App subscribes to the [Push event](../operators/github-apps.md).
Because the push trigger has `reactivates: [completed]`, a push also starts a new Attempt after the Work Item completed.
During a Human Handoff a push only moves the head, as in the legacy Workflow: the work stays stopped until a human resumes it, on the pushed head.
Write `reactivates: true` to let a push also resume a Work Item in Human Handoff, or remove `reactivates` so that a push starts nothing once an Attempt ended; see [Workflow triggers](../reference/repository-configuration.md#workflow-triggers).

## When a person requests changes

A person who [requests changes](../reference/repository-configuration.md#reviews), in the UI or on GitHub, starts the Developer in `review_fix`, who reads the Review with its inline comments.
The checks and the Reviewer follow, as after the Reviewer's own request.
On a completed Work Item, which is where most people review, it starts a new Attempt.
Every such Review starts agents, which costs tokens.

A Review that a person gives while another Stage runs waits until that Stage has ended.
When the Reviewer requests changes meanwhile, too, the Developer runs once and addresses both.
The Developer does not start for a waiting Review when the Reviewer approves first, which ends the Attempt, when the running Stage moves the work to Human Handoff first, or when the pull request gets a new commit first, such as from `ci_fix` or from a `review_fix` that already runs, because the Review is of the commit before.
The timeline tells each of these; the person then looks at the current commit and gives the Review again if it still applies.

Once `review_fix` has started twice in the Attempt, a request for changes does not wait: it stops the running Stage, also `review_fix` itself, and moves the work to Human Handoff at once.
**Resume** starts the stopped Stage again, in a new Attempt with fresh budgets.
A stopped `review_fix` then reads the Review; after any other Stage, the person gives the Review again to start the Developer.
During a Human Handoff the Review starts nothing, and a person resumes the work.

This trigger of `review_fix` does it, in `development.yaml` and in [`planned-development.yaml`](planning-workflow.md):

```yaml
      - review: changes_requested
        reactivates: [completed]
```

- **To let a person's Review start nothing**, remove these two lines; the rest of the Stage can stay as it is.
  The agents then read the Review when they next work on the Work Item, and a person who asks for changes also has to resume the work.
- **To let it count only while an Attempt is active**, remove only the line with `reactivates`.

A copy of the template from before it had this trigger starts nothing for a person's Review.
To add it, change the inputs and the triggers of `review_fix`:

```yaml
stages:
  review_fix:
    # ...
    inputs: [work_item, change_proposal, {event: {optional: true}}, {review: {optional: true}}]
    triggers:
      - omnigrex_event: review.changes_requested
      - review: changes_requested
        reactivates: [completed]
```

The first trigger is the Reviewer agent's verdict, which comes with the `event` input, and the second one a person's, which comes with the `review` input, so both inputs are optional.
Take over the instructions of the Stage from the template, too, because the earlier ones name only the review that the event reports.

A Review that only comments never starts a Stage, and `review: approved` works in the same way for an approval.
On GitHub the trigger needs repository write permission, or the `actor` that you name; [in the UI it needs none](../reference/repository-configuration.md#reviews).
An approval in the UI can start a Stage, but it is a comment on the pull request and never counts for a branch that requires approving reviews: people give that approval on GitHub.

## Change budgets

`max_activations_per_attempt` limits how often each agent Stage runs in one Attempt.
A Stage whose budget is used up moves the Work Item to Human Handoff, and resuming starts a new Attempt with fresh budgets.
A Stage's `on_limit_exhausted` may instead route its first exhaustion in an Attempt to another Stage; see [Routing an exhausted budget](../reference/repository-configuration.md#routing-an-exhausted-budget).
Budgets are never reset within an Attempt, also not by a passing CI run.

- `ci_fix: 3` allows three CI repairs; the fourth CI failure hands off.
- `review_fix: 2` allows two rounds of requested changes; the third changes-requested review hands off, as in the legacy Workflow.
  A person's requests count, too, but one on a completed Work Item starts a new Attempt with fresh budgets.
- `review: 3` allows the three reviews that two fixes need.
  Keep it one above `review_fix`: every fix leads to another review, and a review refused by its budget hands off before the Reviewer could approve.

The CI deadline is the `deadline` of the `ci` Stage, from `1s` to `2h`.
A Turn that fails for an infrastructure cause is retried under the deployment's `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT`, one retry by default as in the legacy Workflow, which the operator sets; see [deployment configuration](../reference/deployment-configuration.md).

## The `omnigrex:developing` label

The Issue shows `omnigrex:developing` while one of the three Developer Stages works, as in the legacy Workflow.
The three Stages declare it as their shared `status` indicator, so Omnigrex removes it when the Stage ends, whatever the way out, and no hook or outcome action needs to.
The label stays while a Stage waits for an answer to its question, because the Stage is still active.
