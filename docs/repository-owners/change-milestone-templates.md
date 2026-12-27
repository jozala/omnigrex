# Change the milestone templates

[Repository-owner guide](README.md) · [Deliver a milestone](deliver-a-milestone.md)

Each variant below changes only the Definitions and Agent Profiles.
Keep every `needs_human_input` outcome of the `slice` Definition sending `slice.asks` with `to: source`, so the Dispatcher still relays questions, and run doctor after the change.

## Fold ATDD into development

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

## Add a CI red check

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

## Add a documentation review Stage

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

## Gate slice planning on a human command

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

## Other changes

- Change the most slices in flight in the instructions of `.omnigrex/team/dispatcher.md`.
- Let the Dispatcher comment on every wake by giving `waiting` the `github_comment` action of `dispatched`.
- Change a budget with the Stage's `max_activations_per_attempt`, the most slices per milestone with `max_per_source` in the `slice` Definition's `started_by`, and the merge method with the `merge` Stage's `method`.
- To merge the plan yourself, remove `merge` from `publish_plan` and `publish_final`: the Side Pull Request stays open for you, and the Stage ends once it is open.
- The `planner` Profile's [`max_steps`](../reference/agent-step-budgets.md) bounds each Planner Turn, also the acceptance that checks every clause of the approved record.
  For a milestone with many clauses, raise it in `.omnigrex/team/planner.md`, or set `unlimited`; the change applies to every Stage that runs the `planner` Profile.
