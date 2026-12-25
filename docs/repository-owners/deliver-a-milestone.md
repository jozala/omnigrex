# Deliver a milestone

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

Two Workflow templates deliver a milestone in vertical slices with no human step except where an agent decides that it needs a human.
In the `milestone` Workflow, a Planner designs the milestone with you, and after you choose `dispatch` a Dispatcher starts each slice as a Work Item of the `slice` Workflow, which plans, writes acceptance tests, implements, passes CI and two reviews, and merges on its own.
When every slice is resolved, the same Planner checks the default branch against the approved design and either accepts the delivery or starts another round of slices for what is missing.

The templates are this repository's own Workflow Definitions, [`.omnigrex/workflows/milestone.yaml`](../../.omnigrex/workflows/milestone.yaml) and [`.omnigrex/workflows/slice.yaml`](../../.omnigrex/workflows/slice.yaml).
Their comments explain each Stage, and the test suite replays a whole milestone on exactly these files.
They are defaults: every variant in [Change the templates](#change-the-templates) is a Definition or Agent Profile change, never a code change.

## Before you start

- [Connect the repository](connect-a-repository.md) and [configure its agents](configure-agents.md), as for the [development Workflow](development-workflow.md).
- Run CI on pull requests and on pushes to the default branch: the slices wait for the pull request's checks, and the milestone waits for every check on the default branch after the last slice merged, such as deployment checks that run only there.
- On a default branch that requires approving reviews, give the Developer App the bypass that [Merge into a branch that requires approving reviews](#merge-into-a-branch-that-requires-approving-reviews) recommends, or every merge hands off to a human.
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
   The inbox lists both.
   It also lists the milestone while it waits for its slices, because it is idle then, too.
   When its entry shows an update of the Dispatcher and not a new plan, do nothing: neither `dispatch` nor `redesign` is needed, and the milestone goes on by itself.
   The exception is a `redesign` whose plan you did not dispatch yet: it still waits for your `dispatch`, also when a later update of the Dispatcher stands in the entry.
   To drop a slice, the milestone's author, who created it, first says so in a comment on the milestone and then closes the slice; anybody else asks the author.
   The closing wakes the Dispatcher, which reads the comment then, and without the comment the acceptance counts the slice's clauses as gaps.
8. When every slice is resolved, the Planner accepts the delivery, and the accepted plan reaches the default branch through another Side Pull Request, which completes the milestone.

A later `redesign` writes a new plan revision, and your next `dispatch` publishes it and wakes the Dispatcher, unless [an acceptance comes in between](#a-redesign-around-the-acceptance); meanwhile the Dispatcher starts slices from the published plan, and every slice keeps reading the plan it was started under, its [Pinned plan](../reference/repository-configuration.md#pinned-plans-and-get_plan).
`dispatch` on a completed milestone starts it again from the publish Stage.
Closing the milestone closes none of its slices: they continue, and Omnigrex comments with the slices that stay open.
A milestone without a Linked Issue starts slices without one: labels and comments are skipped, and the plans, the Dispatcher's updates, and the ATDD commits stand in the conversations.

## The milestone template

| Stage | Runs | Starts when | Budget per Attempt |
| --- | --- | --- | --- |
| `design` | `planner` | The Attempt starts, or a human runs `redesign` | 10 |
| `publish_plan` | A [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages) with `merge` | A human runs `dispatch`, also on a completed milestone, or acceptance finds gaps | None |
| `dispatch` | `dispatcher` | The plan is published, or a slice finished, asks, stopped, or was closed | 200 |
| `main_checks` | A [CI gate on the default branch](../reference/repository-configuration.md#checks-on-the-default-branch) with `checks: all` and a 4h deadline | The Dispatcher declares every slice resolved | None |
| `acceptance` | `planner` | `main_checks` passed, failed, or timed out | 3 |
| `publish_final` | A publish Stage with `merge` | Acceptance accepted the delivery | None |

`design`'s `designed` outcome replaces the description with the plan and comments how to go on; it emits no event, so the milestone is idle until a human runs an action.
The `dispatch` budget lets each slice wake the Dispatcher a few times, and the `slice` Definition's `started_by` admits at most 40 slices per milestone, across all its Attempts.
`acceptance` runs at most three times per Attempt: when the third also finds gaps, its follow-up slices still run, and the next `main_checks` result moves the milestone to Human Handoff instead of starting a fourth acceptance.

### What the Dispatcher does

Each time it wakes, the Dispatcher reads the plan with `get_plan` and the state of its slices with `list_work_items`; the event that woke it only says why.
Events replace each other while it is busy, such as while it waits for your answer or while `main_checks` runs, so it acts on that state, never on the event alone.
It counts a slice as resolved when its Change Proposal merged or a human closed it, and starts only the slices that can start now: not started yet, with every slice they depend on merged, in the plan's order, which is their priority.
It records each slice's dependencies with `depends_on`, which Omnigrex shows but does not enforce.
Its Profile keeps at most 4 slices in flight, slices started and not resolved; Omnigrex does not enforce that limit either.
Before it starts a slice that depends on a slice that a human closed, it asks the milestone's author and waits for the answer.

When a slice asks a question or stops in a Human Handoff, the slice sends `slice.asks` or `slice.stopped`, which wakes the Dispatcher.
When the milestone itself stops in a Human Handoff, its slices go on with their own work, and their events wake no Dispatcher until you resume the milestone.
On every wake it relays each slice that waits for an answer, stopped in a Human Handoff, or sits idle until a human runs an action, with the slice's key, Work Item, and title, such as S3 W-12 "Add the greeting file", by which you find it in the overview, or its Issue among the sub-issues of the milestone Issue, its state, the Stage, and a mention of the milestone's author.
It skips a slice that an earlier relay already covered with the same state and the same `state_since`, the time that `list_work_items` reports for the state, so a slice that asks or stops a second time is relayed again.
It cannot read the slice's description or conversation, so it quotes a slice's question or stop only when that slice's own event woke it; otherwise you read the details on the slice's page or Issue.
When the same wake asks you a question of its own, the relays go into that question.
It never answers a slice's question or resumes a slice: you do that on the slice's page or Issue.
It declares `dispatched` when it started a slice or relayed a question, a stop, or a wait, which writes its short status update into the milestone's conversation and on its Issue, if it has one, and `waiting` otherwise, which writes none.
When every slice is resolved and the plan has no slice left to start, it declares `all_resolved`, which comments that the milestone waits for the checks and starts `main_checks`.
It declares it once per round, that is once after it last started a slice or read a new plan revision: a merge also closes the slice, which wakes the Dispatcher a second time, and its Profile then has it declare `waiting`, so the checks and the acceptance run once.

### How acceptance works

`main_checks` waits for every check suite, check run, and commit status on the default branch's head, as it was when `main_checks` started, for up to 4 hours, so the deployment checks that run only after a merge count too; see [`checks: all`](../reference/repository-configuration.md#checks-on-the-default-branch) for Apps whose check suites never complete.
Whatever it decides, `passed`, `failed`, or `timed_out`, it starts `acceptance`, whose prompt names the failing or unfinished checks.
`acceptance` runs the `planner` Profile, so it continues the design Agent Session that holds your answers.
It checks the default branch against the approved record of the published plan clause by clause and relies on CI on the default branch for the gates, heavy ones included; no human qualification step follows.
A clause that the milestone's author changed in the milestone's conversation, other than by asking for a redesign, is judged as changed, and one that the author dropped there is no gap.

- `accepted` is a plan revision whose status says delivered and accepted, with the evidence for each clause and the decisions of the approved record that no slice implemented; `publish_final` publishes it to the same file and merges it, which completes the milestone.
- `gaps_found` is a plan revision with a remaining-work section; `publish_plan` publishes it and wakes the Dispatcher, which starts the follow-up slices, and those slices pin the revision with the remaining work.

### A redesign around the acceptance

What you write to ask for a redesign, and the redesign itself, count only once you dispatched it.
When the acceptance comes first, it judges the published plan, and its own revision names the redesign in one line as not approved.
Dispatching then publishes the acceptance's revision and not the redesign, so to take the redesign up, run `design` again, which reads it: run `redesign`, or resume the milestone once it is completed.
Then dispatch the new plan.

Do not run `redesign` while `acceptance` runs, that is from the end of `main_checks` until the acceptance's plan is published.
The redesign would wait for the acceptance and then run before the publish Stage, which publishes the latest revision, so your redesign would reach the default branch without your approval.

## The slice template

| Stage | Runs | Starts when | Budget per Attempt |
| --- | --- | --- | --- |
| `planning` | `planner` | The Attempt starts | 1 |
| `atdd` | `atdd` | The slice plan is published | 1 |
| `development` | `developer` | ATDD opened the Change Proposal | 1 |
| `ci` | A CI gate on the Change Proposal | Development or a fix published | None |
| `ci_fix` | `developer` | CI failed | 3 |
| `integrity_review` | `integrity-reviewer` | CI passed | 6 |
| `correctness_review` | `correctness-reviewer` | The integrity review approved | 6 |
| `review_fix` | `developer` | A review requested changes | 3 |
| `merge` | A [merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages), `squash` | The correctness review approved | None |
| `resolve_conflict` | `developer` | The merge found a conflict, or a head behind a branch that requires up-to-date branches | 2 |

- `planning` reads the slice's description and conversation and, with `get_plan` at level 1, the milestone plan, and writes a slice plan that names the decisions the slice implements; the plan is posted on the slice's page and Issue and continues directly into `atdd`.
- `atdd` writes the acceptance tests, verifies locally that they fail for the right reason, commits them alone, and opens the Change Proposal; its outcome posts the ATDD commit and the failing output on the slice's page and Issue.
  No CI run proves the tests red by default.
- `development` implements on that Change Proposal without changing the ATDD commit's tests, writes the decision records that the slice plan names, and documents user-facing changes.
- `integrity_review` diffs the tests against the ATDD commit; `correctness_review` checks the slice against the approved record, its decision records, and the documentation of its user-facing changes.
  There is no separate documentation review Stage by default.
- `merge` merges the head that the correctness Reviewer approved and deletes the branch; `merged` ends the Attempt and sends `slice.finished` to the milestone.
- `resolve_conflict` continues the implementing Developer's Agent Session, merges the base branch in, resolves the conflicts, and publishes, so CI and both reviews run again before the merge.
- Every `needs_human_input` outcome sends `slice.asks` to the milestone, and `on_handoff` sends `slice.stopped`; Omnigrex itself sends `work_item.closed` when the slice is closed, by a person or after its merge.

A slice that a human binds with `omnigrex:workflow:slice` runs the same way without a milestone; its events are recorded and start nothing.

## Change the templates

Each variant below changes only the Definitions and Agent Profiles.
Keep every `needs_human_input` outcome of the `slice` Definition sending `slice.asks` with `to: source`, so the Dispatcher still relays questions, and run doctor after the change.

### Fold ATDD into development

Delete the `atdd` Stage and let `development` write the acceptance tests first and start on `plan.ready`.
Its inputs lose `change_proposal`, since `plan.ready` carries no Change Proposal head, and its `event` input then carries the slice plan; its outcome posts the ATDD commit for the integrity review:

```yaml
  development:
    profile: developer
    instructions: >-
      Implement this slice test first.
      The requirement is the slice plan that get_plan returns, the milestone
      plan at level 1, and this Work Item's description with what humans
      wrote in its conversation.
      Write the acceptance tests first, verify locally that they fail for
      the reason the slice has not been built yet, and commit them alone.
      Then make them pass without changing them, write the decision records
      that the slice plan names, and document every user-facing change.
      Start your output with the line "ATDD commit: <full SHA>".
    inputs: [work_item, event]
    status: {github_label: omnigrex:developing}
    triggers:
      - omnigrex_event: plan.ready
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - github_comment:
              text: The integrity review compares the slice's tests with this ATDD commit.
              include_agent_output: true
          - omnigrex_event: proposal.published
      needs_input:
        kind: needs_human_input
        actions:
          - omnigrex_event: slice.asks
            to: source
      blocked:
        kind: blocked
```

The `atdd` Profile can then go, since no Stage names it.

### Add a CI red check

Put a CI gate between `atdd` and `development` that expects the checks to fail: `failed` starts `development`, and `passed`, tests that do not fail, sends the work back to `atdd` once.
Give `atdd` the second trigger, an optional `event` input, and a budget of two, and start `development` on `atdd.red` instead of `atdd.published`:

```yaml
  atdd:
    # profile, instructions, status, and outcomes as in the template
    inputs: [work_item, {event: {optional: true}}]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: plan.ready
      - omnigrex_event: atdd.green

  red_check:
    kind: github_checks
    checks: required
    deadline: 1h
    triggers:
      - omnigrex_event: atdd.published
    outcomes:
      failed:
        actions:
          - omnigrex_event: atdd.red
      passed:
        actions:
          - omnigrex_event: atdd.green

  development:
    # as in the template, except its instructions and its trigger
    instructions: >-
      Implement this slice on the Change Proposal that the ATDD Stage opened.
      The requirement is the slice plan that get_plan returns, the milestone
      plan at level 1, and this Work Item's description with what humans
      wrote in its conversation.
      Make the acceptance tests pass without changing the tests of the ATDD
      commit, which the Stage output that starts with "ATDD commit:" names;
      list_conversation returns it.
      Write the decision records that the slice plan names with the code, and
      document every user-facing change.
    triggers:
      - omnigrex_event: atdd.red
```

Tell `atdd` in its instructions what to do when the event says that CI passed on its tests.
`development`'s `event` input now reports `red_check`'s failing checks, which name no commit, so its instructions point it at the ATDD commit in the Stage output of `atdd` instead.
A second `atdd.green` finds the `atdd` budget used up and moves the slice to Human Handoff.

### Add a documentation review Stage

Add a Reviewer Stage between `correctness_review` and `merge`, with a Profile of its own, and let the correctness Reviewer leave documentation to it.
`correctness_review`'s `approved` emits a new event, and the new Stage's `approved` emits `review.approved`, so the merge merges the head that the last Reviewer approved:

```yaml
  correctness_review:
    # as in the template, except the event of approved
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: correctness.approved

  docs_review:
    profile: docs-reviewer
    instructions: >-
      Review the documentation of the slice's user-facing changes on the
      Change Proposal's current head: every change is documented where the
      repository documents it, and no document contradicts the code.
    inputs: [work_item, change_proposal, event]
    status: {github_label: omnigrex:reviewing}
    max_activations_per_attempt: 6
    triggers:
      - omnigrex_event: correctness.approved
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
      changes_requested:
        kind: review_changes_requested
        actions:
          - omnigrex_event: review.changes_requested
      needs_input:
        kind: needs_human_input
        actions:
          - omnigrex_event: slice.asks
            to: source
      blocked:
        kind: blocked
```

Add `.omnigrex/team/docs-reviewer.md` with the Role `REVIEWER`, and remove the documentation check from the correctness Reviewer's Stage instructions and Profile.

### Gate slice planning on a human command

To read each slice plan before the slice is built, let `planned` stop instead of emitting `plan.ready`, and start `atdd` on a command.
Sending `slice.asks` lets the Dispatcher tell the milestone's author that the slice waits:

```yaml
  planning:
    # as in the template, except the actions of planned
    outcomes:
      planned:
        kind: plan_published
        actions:
          - github_comment:
              text: >-
                The slice plan is below.
                To start the slice, run the action implement in Omnigrex or,
                on the Issue, comment /omnigrex implement.
              include_agent_output: true
          - omnigrex_event: slice.asks
            to: source

  atdd:
    # as in the template, except its trigger
    triggers:
      - omnigrex_action: implement
        description: Start the slice as its plan describes it.
```

The slice is then idle after its plan until somebody runs `implement` on its page, or someone with write permission comments `/omnigrex implement` on its Issue.
The Dispatcher relays an idle slice once for each time it goes idle, even when another event replaced the slice's `slice.asks`, since it relays from the state and the `state_since` that `list_work_items` reports.

### Other changes

- Change the most slices in flight in the instructions of `.omnigrex/team/dispatcher.md`.
- Let the Dispatcher comment on every wake by giving `waiting` the `github_comment` action of `dispatched`.
- Change a budget with the Stage's `max_activations_per_attempt`, the most slices per milestone with `max_per_source` in the `slice` Definition's `started_by`, and the merge method with the `merge` Stage's `method`.
- To merge the plan yourself, remove `merge` from `publish_plan` and `publish_final`: the Side Pull Request stays open for you, and the Stage ends once it is open.
- The `planner` Profile's [`max_steps`](../reference/agent-step-budgets.md) bounds each Planner Turn, also the acceptance that checks every clause of the approved record.
  For a milestone with many clauses, raise it in `.omnigrex/team/planner.md`, or set `unlimited`; the change applies to every Stage that runs the `planner` Profile.

## Merge into a branch that requires approving reviews

The slices' merge Stage and the milestone's publish Stages merge with the Developer App.
On a default branch that requires approving reviews, GitHub refuses those merges unless the Developer App may bypass that requirement, and each refused merge moves its Work Item to Human Handoff.
Omnigrex does not count on GitHub for the review there: the merge Stage merges only the head that the correctness Reviewer approved, and a Side Pull Request carries only the plan text that Omnigrex holds.
The bypass is an accepted risk: an orchestrator bug, or anyone who holds the Developer App's private key, could merge an unreviewed pull request into that branch, as they already can on a branch that requires no approving review.

Omnigrex recommends this narrow setup and does not enforce it.
Doctor reports a missing bypass as a notice, for each rule that requires approving reviews that the Developer App cannot bypass, or when it cannot read whether the Developer App can, and accepts any bypass that lets the Developer App merge.

The recommended setup splits the default branch's rules into two rulesets:

- one that holds only the approval requirement, with the Developer App on its bypass list in the bypass mode "For pull requests only", the API's `bypass_mode: pull_request`;
- one that holds the required status checks and the other branch rules, with no bypass.

A ruleset's bypass list covers the whole ruleset, so the Developer App can then merge a pull request past the approvals, but it can never push to the branch directly, since a direct push is no pull request, and never skip the required checks of the other ruleset.

Verified on 2026-12-21 on a test repository, with the approval ruleset created by following the steps below with one required approval, and a checks ruleset with a required status check, deletion protection, and force-push blocking.
A repository administrator without the bypass saw an unapproved pull request with a passing check as blocked until reviewed.
As the Developer App:

- merging that pull request without an approval succeeded (HTTP 200);
- merging a pull request whose required check failed was refused (HTTP 405, a repository rule violation for the failing check);
- pushing directly to the default branch was refused (HTTP 409, a repository rule violation: changes must be made through a pull request).

### Create the approval ruleset

1. In the repository on GitHub, open **Settings**, then **Rules**, then **Rulesets**.
2. Click **New ruleset**, then **New branch ruleset**.
3. Name it, such as `default branch: approving reviews`, and set **Enforcement status** to **Active**.
4. Under **Bypass list**, click **Add bypass**, select the Developer App among the apps, and click **Add selected**.
   The App appears in the list only while it is installed on the repository.
5. In the Developer App's row of the bypass list, change **Always allow** to **For pull requests only**.
6. Under **Target branches**, click **Add target**, then **Include default branch**.
7. Under **Branch rules**, select **Require a pull request before merging**, and clear every other rule that is selected, such as **Restrict deletions** and **Block force pushes**, which the other ruleset holds.
8. Under **Require a pull request before merging**, set **Required approvals** to the number of approving reviews you require, and keep any other pull request options you use, such as code owner review.
9. Click **Create**.

### Create the checks ruleset

1. Click **New ruleset**, then **New branch ruleset** again.
2. Name it, such as `default branch: checks`, and set **Enforcement status** to **Active**.
3. Leave **Bypass list** empty.
4. Under **Target branches**, click **Add target**, then **Include default branch**.
5. Under **Branch rules**, select **Restrict deletions**, **Block force pushes**, and **Require status checks to pass**.
6. Under **Require status checks to pass**, click **Add checks** and add each check that must pass before a merge.
   Select **Require branches to be up to date before merging** only if you want it: the merge Stage then sends a slice that is behind back to its Developer, and a Side Pull Request of the milestone that falls behind moves the milestone to Human Handoff: close the Side Pull Request, or merge it yourself, then add `omnigrex:run` to the milestone Issue to resume.
7. Click **Create**.

Then move any approval requirement out of other rulesets and classic branch protection, since a rule that the Developer App cannot bypass still refuses its merges, and run doctor: it reports no missing bypass once the Developer App can bypass every rule that requires approving reviews.
For classic branch protection instead of rulesets, add the Developer App to the apps allowed to bypass required pull requests, as the [merge Stage reference](../reference/repository-configuration.md#merge-stage-github_merge-stages) describes; that bypass also lets it push directly.

## What Omnigrex does not do

- It never closes a slice when the milestone closes, and the Dispatcher never answers, resumes, or closes a slice.
- It records `depends_on` but starts, holds back, or orders no slice by it, and it does not enforce the Dispatcher's limit of slices in flight.
- Each Profile keeps one Agent Session per Work Item; there is no fresh Agent Session per activation.
- There is no repository grilling skill: the Planner's built-in discovery procedure does the grilling.

The [M7 plan](../plans/m7-dispatcher.md) and [decision 0102](../decisions/0102-deliver-a-milestone-through-a-dispatcher-and-accept-it-by-its-planner.md) record why the templates work this way.
