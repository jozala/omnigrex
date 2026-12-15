# Omnigrex 2.0 milestone M6: the Planner

## Document status

**Status: delivered on main through slices P1 to P6 (P1 in #292, P2 in #291, P3 in #290, P4 in #293, P5 in #294, P6 in #295) and qualified at 196a53c0: CI passed on every slice pull request, the Docker Pi gates passed locally, and `mise run test-microsandbox` and the Docker upgrade gate passed on a Linux/KVM host on 2026-12-15.**
Mariusz settled the design in a design review on 2026-12-14 and 2026-12-15; this document cites those decisions as "(M6-Q7)" to keep them apart from the phase-two decisions Q1-Q34.
Section 2 records every approved clause, and section 3 turns them into design; section 3 never narrows a clause of section 2.
Eight points that the plan's own audits raised after the design review were decided by Mariusz on 2026-12-15 (M6-Q19 to Q26, section 4).
Mariusz authorized implementation on 2026-12-15 under the delivery process of section 6.2, slice by slice without per-PR approval, with escalation to him only for important decisions; the earlier phase-one and phase-two authorization does not extend to M6.
It builds on the [phase-two plan](omnigrex-2.0-phase-2-configurable-coordinator.md), whose decisions and terms it uses, and does not authorize production deployment or release tags.
This file under `docs/plans/` is the authoritative copy of the M6 plan.

## 1. Context and scope

Omnigrex 2.0 runs repository-owned Workflow Definitions on the configurable coordinator, with no planning Stage.
The `PLANNER` Role and `.omnigrex/team/planner.md` exist, but no outcome kind lets a Planner declare a result, so a Definition with a Planner Stage fails to load today (decision 0080).
The phase-two plan left the Planner to milestone M6 because the original idea changed legacy planning semantics: development started directly from a plan, the plan replaced the Issue description, and agents asked the Planner questions through comment loops.
This plan settles each of those.

M6 adds the Planner as configuration on top of generic primitives:

- A long Stage output on `complete_stage` and a `plan_published` outcome kind that the `PLANNER` Role declares.
- Actions that show a Stage output as an Issue comment, as the Issue description, or as a new Issue.
- A generic `idle` state with its own indicator, for an ACTIVE Attempt that waits for a human trigger.
- An `issue` input that inlines every comment with its author and kind.
- Two templates: planning and implementation on the same Issue, and planning that creates a new Issue for the `development` Workflow, whose behavior stays unchanged (M6-Q16 as amended 2026-12-15).

A Definition without planning behaves as today, apart from the `issue` input, whose change applies to every Stage that takes it (M6-Q14).

## 2. Approved design record

Every clause below was approved by Mariusz; slices, tests, and reviews take their requirements from this section.

### M6-Q1 The Planner is a configurable Stage

The Planner is a configurable Stage built from the generic primitives: a Planner Role and Profile run a `planning` Stage like any other.
M6 adds only missing generic pieces, such as a plan-publication outcome kind, input changes, and new actions.
Nothing in the coordinator is specific to the Planner.
A Definition without planning behaves exactly as today.

### M6-Q2 Each Definition chooses how implementation is authorized

Each Definition chooses whether implementation needs human authorization.
It can auto-chain, where the plan outcome emits an `omnigrex_event` that starts `development`.
It can gate on a human, where `development` has a `github_label` or `github_command` trigger with the default write-or-above actor policy.
The shipped templates keep the human gate.

### M6-Q3 No agent-to-agent questions in M6

Agent-to-agent questions, such as a Developer or Reviewer asking the Planner, are out of M6.
An agent that needs an answer asks a human through clarification.
Agent-to-agent questions get their own design review later if real use shows a need.

### M6-Q4 Plans are recorded in Omnigrex and shown by Definition actions

Each plan revision is recorded in Omnigrex, immutable, as the Stage output of M6-Q5.
Where it shows on GitHub is chosen by Definition actions on the plan outcome:

1. As an Issue comment: the existing `github_comment` action with `include_agent_output: true`, with the comment cap raised to fit a plan; GitHub allows about 65K characters.
2. As the Issue description: a new action `github_issue_description_update` with `include_agent_output: true`.
   It overwrites the description without checking for human edits made meanwhile; overwriting a human edit is accepted.
3. As a new Issue: see M6-Q10.

The Issue description is the durable place where a returning reader looks.

### M6-Q5 `complete_stage` carries a long output

`complete_stage` gets an optional long `output` field: a Markdown document of up to about 60K characters, so it fits GitHub's body limit with a header.
An output over the limit is rejected, never truncated.
The output is recorded immutably as the Stage's output for that activation.
A new outcome kind `plan_published` requires `output`, and only the `PLANNER` Role may declare it; this also fixes that no Planner Stage can load today.
Actions show the output with `include_agent_output`.
Any Stage may use `output`, for example for a Reviewer report.
Nothing of the plan shows before the Stage ends: clarification questions are posted when they are asked, through `request_clarification`, and the Planner has `comment_on_issue` for progress notes.

### M6-Q6 A plan is free Markdown

The plan is free Markdown, shaped by the Planner Profile's instructions: `.omnigrex/team/planner.md` suggests sections such as requirements, approach, assumptions, and acceptance criteria, as guidance and not as a schema.
A plan revision is the output text, the summary, a revision number (P1, P2, and so on), and the default-branch commit the Planner investigated; Omnigrex captures the revision number and the commit itself.
The legacy fields are dropped: draft or proposed status, unresolved decisions, the evidence list, `decision_response_ids`, and `confirm-plan`.

### M6-Q7 Planner authority

The `PLANNER` Role keeps its read and CI tools, including `list_issue_comments`, and `refresh_default_branch`, `comment_on_issue`, `complete_stage`, and file edits in a disposable workspace.
It gains the clarification tools `request_clarification`, `resolve_clarification`, `assess_human_input`, and `get_collaboration_record`.
It never gets `publish_changes`, `open_pr`, or `submit_review`.

### M6-Q9 Replanning uses the current Issue

Replanning means that the planning Stage runs again, for example after human feedback and `/omnigrex replan`, and publishes a new revision.
It reads the current Issue, its description and its comments.
Omnigrex keeps no separate copy of the original request.

### M6-Q10 A plan can create a new Issue

A `github_issue_create` action creates a new Issue from the plan:

- Title: the source Issue's title, with an optional configured literal prefix.
- Body: the agent output, the plan, with a "Planned in #N" line.
- Labels: the configured labels.
- It comments on the source Issue with a link to the new Issue, so the two link both ways.

It does not start a Workflow.
A human adds the binding label `omnigrex:workflow:<name>` to the new Issue, which is the human authorization of M6-Q2 with the write-or-above actor policy.
Omnigrex cannot add a binding label itself, because events it authors are ignored (phase-two Q16), so Definition validation rejects a binding label in a label action.
Auto-starting the new Workflow, with Omnigrex binding a Work Item directly with recorded provenance, is a possible later option of this action and not part of M6.
A Work Item never moves to another Issue: planning and implementation become two Workflows on two Issues.
Going back from development to the Planner could later be added as a Stage or an action.

### M6-Q11 The source Issue stays open

In the new-Issue variant the source Issue stays open; there is no automatic close in M6.
Whether an Issue that Omnigrex itself closes is handled correctly must be checked before an automatic close is offered.
A `close_source` option can come later.

### M6-Q12 Ordering uses the single-activation queue

Ordering relies on the existing single-activation queue (phase-two Q15): one active activation per Work Item, a FIFO queue, and a Stage that waits for human input stays active.
There is no `rejected_while`, no `depends_on`, and no waiting Stage.
`/omnigrex implement` during planning waits in the queue and then implements the latest plan, so "implement" means "implement the plan once planning is done".
The accepted cost: after a replan request followed by `implement`, development builds a plan that nobody read first.

### M6-Q13 No `stage_output` input

There is no `stage_output` input: no Stage pulls another Stage's output by name, and data moves between Stages only when the producer pushes it in an explicit `omnigrex_event`.
The plan reaches the Developer through the `issue` input in the description and new-Issue variants, and in the comment-only variant through the inlined comments of M6-Q14 or `list_issue_comments`.
Per-trigger input mappings (`from:` and `to:`) are not added; a Stage lists its sources by name (phase-two Q17).
For example, a same-Issue `development` Stage takes `inputs: [issue]` with a `github_command: implement` trigger.

### M6-Q14 The `issue` input inlines every comment

The `issue` input inlines all comments, removing today's filter that inlines only comments by GitHub `User` accounts.
Each comment is attributed with its author and its kind: human, bot, or Omnigrex.
The newest-that-fit budget and the count of left-out older comments stay.
Role guidance says that requirements come from human comments and that bot and Omnigrex comments are context.
Comments are never parsed as commands.
This also changes what the existing `development.yaml` Stages see.

### M6-Q15 Replanning is allowed at any time

Replanning is allowed at any time; Omnigrex does not enforce "only before development starts".
A late `/omnigrex replan` waits in the queue (M6-Q12), runs between Stages, and updates the plan, and later Stages such as CI fix, review, and review fix read the new plan through `issue`.
The running Developer is not interrupted.
The template documentation advises replanning only before `/omnigrex implement`.
A generic trigger condition can come later if real use shows a need.
Issue #166, a Developer returning evidence to the Planner, is re-scoped later as a design on top of M6; its legacy PR #220 was closed as obsolete on 2026-12-15.

### M6-Q16 Two new templates

M6 ships two new templates and keeps `development.yaml` unchanged, so the phase-two parity tests stay meaningful:

1. `planned-development.yaml`, on the same Issue: the binding starts `planning`; the plan replaces the Issue description, and a short comment says how to continue; a human comments `/omnigrex replan` after feedback or `/omnigrex implement`; then `development`, `ci`, `ci_fix`, `review`, and `review_fix` run as in `development.yaml`, duplicated because a Definition is one file; `planning` has `max_activations_per_attempt: 5`.
2. `planning.yaml`, on a new Issue: one `planning` Stage whose plan outcome creates the new Issue and ends the Attempt; a human adds `omnigrex:workflow:development` to the new Issue, and the unchanged `development.yaml` runs.

Each template is the acceptance test of its new action.
The comment-only variant is a documented snippet.
Amended 2026-12-15: Mariusz decided after the review of slice P4 that `development.yaml` stays behaviorally unchanged except that the instructions of its `development`, `ci_fix`, `review`, and `review_fix` Stages name the Issue description, also when Omnigrex wrote it, such as a published plan, as the requirement, so a plan is the requirement in later Stages and on Issues that Omnigrex creates; the phase-two parity goldens are unchanged.

### M6-Q17 A generic `idle` state

A new generic state `idle`, an ACTIVE Attempt with nothing running or queued, gets a level-based indicator declared in `states:`, for example `idle: {github_label: omnigrex:plan-ready}`, projected like every indicator.
Edge-based label actions for states are rejected (decisions 0083 and 0089).
The plan checks that the validator accepts an outcome that neither emits an event nor ends the Attempt (section 5 records the result).

### M6-Q18 Delivery

M6 is delivered as vertical slices straight to main, without an integration branch, because M6 only adds to the coordinator.
Each slice is releasable and goes through ATDD scenarios first, on the memory and PostgreSQL targets, then implementation, two independent reviews, fix rounds, and a PR to main.
This plan and its decision records come first and are reviewed by Mariusz.
Running the slices without per-PR approval needs a fresh go-ahead from Mariusz.

### M6-Q19 An output renders as Markdown

An output is rendered on GitHub as normal Markdown, not quoted: mentions are broken, `/omnigrex` lines are escaped, and HTML comments are stripped so no Omnigrex marker can be forged.
Summaries keep today's quoted rendering.
Amended 2026-12-15: Mariusz decided after the review of slice P1 that an output keeps live the mentions of the Work Item Issue's human participants (its author, its assignees, and the Users who commented on it) and breaks every other mention and every team mention, code included, so its safety does not depend on parsing Markdown as GitHub does ([decision 0093](../decisions/0093-show-a-stage-output-on-github-through-definition-actions.md)).

### M6-Q20 `include_agent_output` shows the output

`include_agent_output` shows the output when the declaration has one, and the summary otherwise.

### M6-Q21 A Planner may declare `blocked` but not `done`

`PLANNER` may declare `blocked`, so a Planner that cannot write a plan hands the Work Item to a human with its reason.
`PLANNER` may not declare `done`.

### M6-Q22 The `event` input carries everything

When an outcome emits an `omnigrex_event`, the `event` input of the Stage it starts carries everything the declaration had: the summary and the output.
Mariusz named configurability as the alternative ("event input should carry everything. Alternatively it should be configurable somehow").
The plan adds no configuration: a Stage that does not want the event leaves `event` out of its inputs, which also drops the summary and the event's provenance, so configurability can still be added later if a Stage needs only part of it.

### M6-Q23 The Issue body bound fits an output

The `issue` input's Issue body bound rises from 8000 characters to the output limit, 60,000 bytes, so the Developer's prompt carries the whole plan.
This amends decision 0091; the comment budget stays 16,000 characters.
M6-Q25 sets the exact bound.

### M6-Q24 An output that would not fit on GitHub is rejected at `complete_stage`

`complete_stage` rejects an output that would not fit on GitHub once rendered, so the agent shortens it in the same Turn: the provider computes the rendered size of the output under each action of the declared outcome, including the action's own text, and the call fails with the reason when one would exceed GitHub's body limit.
Nothing is ever cut or handed off for size.
Mariusz asked whether Omnigrex could instead fall back to attaching a file to the Issue; GitHub's API offers no Issue attachments, so the possible fallbacks, a Gist or a file committed to a branch, stay later alternatives.

### M6-Q25 The `issue` input inlines the whole Issue body

The `issue` input inlines the whole Issue body, up to GitHub's own 65,536-byte maximum, so it is never cut.

### M6-Q26 No placement limit for the new actions

`github_issue_description_update` and `github_issue_create` are not limited to outcomes whose kind requires an output.
With `include_agent_output` on a declaration without an output they publish the summary (M6-Q20).

### Also agreed

- The `output` gets the same default redaction as a summary (decision 0080, LL3).
- Out of M6: agent-to-agent questions, auto-start on a created Issue, closing the source Issue, per-trigger input mappings, and issue #166.
- M6-Q8 was superseded by M6-Q15 and has no clause of its own.

## 3. Design

### 3.1 Stage output

- `complete_stage(outcome, summary, output?)` accepts an optional `output` of at most 60,000 bytes of UTF-8 text, about 60K characters, so that the rendered output with its header and marker fits GitHub's 65,536-byte body; a longer output fails the call with a clear error and nothing is recorded (M6-Q5).
- An output is never cut on GitHub: `complete_stage` asks the provider for the rendered size of the output under each action of the declared outcome, including the action's own text, and rejects the call with the reason when one would exceed GitHub's 65,536-byte body, so the agent shortens it in the same Turn (M6-Q24).
- An output renders as Markdown with `/omnigrex` lines escaped and HTML comments stripped, including an unterminated `<!--`, and with control characters other than line feeds and tabs removed as for summaries; summaries stay quoted (M6-Q19).
- An output keeps live the mentions of the Work Item Issue's human participants, its author, its assignees, and the Users who commented on it, and breaks every other mention and every team mention, code included, in passes over the whole output that parse no Markdown; the provider reads the participants when it publishes the output, and sizes it at `complete_stage` with every mention broken (M6-Q19 as amended 2026-12-15).
- The output is stored with the accepted declaration, immutable, with a redacted copy computed like the summary's (decision 0080, LL3); logs never carry the unredacted copy.
- An outcome kind declares whether it requires an output; `plan_published` does, and the other kinds accept one optionally.
- A replayed `complete_stage` with the same operation returns the recorded result; a different output under the same operation is refused like any changed replay.
- `include_agent_output` shows the output when the declaration has one, and the summary otherwise (M6-Q20).
- An `omnigrex_event` passes the whole declaration, summary and output, to the `event` input of the Stage it starts (M6-Q22).
- Every action receives the output in its action context next to the summary, in both copies, like the summary (decisions 0080 and 0083).

### 3.2 The `plan_published` outcome kind

- Declarer: `PLANNER` only; its evidence is a non-empty output (M6-Q5).
- The core verifies it, so the GitHub provider adds `plan_published` to the outcome kinds its `Evidence` lists; without that a Definition that uses it fails to load (decision 0087, phase-two Q33).
- The coordinator numbers plan revisions per Work Item (P1, P2, and so on) and records with each the default-branch commit the Planner's Turn investigated, taken from the Turn's workspace base or its latest `refresh_default_branch` (M6-Q6).
- The revision number and the commit are recorded with the declaration and logged; M6 adds no text variables to actions, so they are not shown on GitHub.
- `PLANNER` also becomes a declarer of `needs_human_input`, which decision 0080 grants only to Developer and Reviewer, so a Planner can ask a human through the clarification tools of M6-Q7.
- `PLANNER` also declares `blocked`, and never `done` (M6-Q21).

### 3.3 Planner Role and Profile

- The `PLANNER` Role Policy gains the clarification tools of M6-Q7 and keeps everything else it has; it never gets `publish_changes`, `open_pr`, or `submit_review`.
- The built-in Planner guidance says how to write a plan as the `output` of `plan_published` and how to ask through clarification.
- `.omnigrex/team/planner.md` suggests plan sections as guidance (M6-Q6).

### 3.4 Actions

- `github_comment` already appends agent text up to GitHub's 65,536-byte body limit; only the Definition's own comment text is capped at 4096 characters, so M6-Q4's raised cap needs no change to that cap.
  With an output, it publishes the whole output in one comment, never cut, as section 3.1 states (M6-Q4).
- `github_issue_description_update` replaces the Issue body with the rendered output and a hidden Omnigrex marker, with no header (M6-Q4).
  It is idempotent: a retry whose earlier try was applied finds its own marker in the body and writes nothing.
  It does not compare the body with an earlier read.
- `github_issue_create` (M6-Q10):
  - Creates an Issue in the Work Item's repository, through the same Omnigrex App that runs the Definition's other GitHub actions, with the source title, an optional literal `title_prefix`, a body of the rendered output, a "Planned in #N" line, and a hidden Omnigrex marker, and the configured `labels`.
  - Comments on the source Issue with a link to the new Issue.
  - Is idempotent: a retry after an uncertain create finds the Issue it created before by listing the repository's recent Issues created by the Omnigrex App and matching a hidden marker that carries the effect's identity, and never creates a second one; it does not rely on GitHub search, whose index lags.
  - Starts no Workflow; Definition validation rejects a binding label (`omnigrex:workflow:*`) in its `labels` and in every label action.
- The two new actions may appear wherever `github_comment` may, with the same rules: `include_agent_output` only in an agent Stage's outcome actions and in `on_handoff` (`internal/coordinator/definition/actions.go`), and a literal `text` anywhere; with `include_agent_output` on a declaration without an output they publish the summary (M6-Q20, M6-Q26).
- Both new actions run as ordered durable effect jobs with bounded retries, and exhaustion escalates to Human Handoff unless `ignore_failure` is set (phase-two Q14).
- The GitHub App needs no new permission for either action, since the App already writes Issues (labels and comments); slice P4 confirms this against the operator documentation.

### 3.5 The `idle` state

- An Attempt is `idle` while it is ACTIVE and no activation is active or queued (M6-Q17).
- `states:` accepts `idle` with an indicator, projected level-based by the existing presentation job, distinct from every other state's indicator and every Stage status (decision 0089).
- `idle` is a presentation of an ACTIVE Attempt and not a new Attempt state: the Attempt states of decision 0083 stay ACTIVE, COMPLETED, Human Handoff, and CANCELLED.

### 3.6 The `issue` input

- The `issue` input inlines the newest comments that fit the 16,000-character budget, whatever their author, and says how many older comments it left out (M6-Q14).
- Each comment is attributed with its author's login and kind: human for a GitHub `User`, Omnigrex for either of the deployment's Omnigrex Apps (Developer and Reviewer), and bot for any other App or bot.
- Agent text in Omnigrex comments stays as Omnigrex published it; nothing in an inlined comment is parsed as a command.
- The built-in guidance of every Role that takes `issue`, the Developer, Reviewer, and Planner, says that requirements come from human comments and that bot and Omnigrex comments are context, unless the Stage instructions name an Omnigrex-authored text, such as the plan in the description or a plan comment, as the requirement (M6-Q13, M6-Q14).
- This replaces the clause of decision 0091 that never inlines comments of Apps and bots.
- Triggers are unchanged: events that an App, a bot, or Omnigrex causes still never fire a trigger (decision 0079).
- The resume context of decision 0091, the User comments written after a Human Handoff, is unchanged (LL5); only the `issue` input changes.
- The `issue` input inlines the whole Issue body, up to GitHub's 65,536-byte maximum, instead of cutting it at 8000 characters, amending decision 0091; the comment budget stays 16,000 characters (M6-Q23, M6-Q25).

### 3.7 Templates

`planned-development.yaml` and `planning.yaml` are as M6-Q16 states.
Illustrative shape of the same-Issue template's first two Stages; the final syntax follows the registries:

```yaml
states:
  idle: {github_label: omnigrex:plan-ready}
  completed: {github_label: omnigrex:pr-ready}
  human_handoff: {github_label: omnigrex:needs-human}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}

stages:
  planning:
    profile: planner
    instructions: Investigate the Issue and write an implementation plan.
    inputs: [issue]
    status: {github_label: omnigrex:planning}
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - github_command: replan
    outcomes:
      planned:
        kind: plan_published
        description: Declare when your output is the complete plan.
        actions:
          - github_issue_description_update: {include_agent_output: true}
          - github_comment:
              text: >-
                The plan is in the description.
                Comment /omnigrex implement to start,
                or write feedback and comment /omnigrex replan.
      needs_input: {kind: needs_human_input, description: ...}
      blocked: {kind: blocked, description: ...}
  development:
    profile: developer
    instructions: Implement the plan in the Issue description.
    inputs: [issue]
    status: {github_label: omnigrex:developing}
    triggers:
      - github_command: implement
    # outcomes, then ci, ci_fix, review, and review_fix as in development.yaml
```

The documentation shows the comment-only variant as a snippet: a `github_comment` action with `include_agent_output: true`, and Developer instructions that point at the plan comment.

## 4. Points raised after the design review

Writing this plan and auditing it raised five points that the design review had not settled; Mariusz decided them on 2026-12-15, and section 2 records them as M6-Q19 to Q23.

- Rendering (M6-Q19): decision 0080 publishes agent text as quoted Markdown with `&` and `<` escaped, which would show a plan in the Issue description entirely as a quote and show `&lt;` inside code blocks; an output therefore renders as Markdown, and summaries keep the quoted rendering.
- `include_agent_output` (M6-Q20): it showed the summary; it now shows the output when there is one, so existing Definitions are unchanged.
- Planner kinds (M6-Q21): `blocked` lets a Planner that cannot plan hand off with its reason; `done` is withheld because a planning Stage that ends without a plan gives its Workflow nothing to continue with.
- Event payload (M6-Q22): an auto-chained Stage receives the whole declaration; a Stage that does not want it leaves `event` out of its inputs, so no configuration is added.
- Issue body bound (M6-Q23): the 8000-character bound would cut a plan in the description or a new Issue's body in the Developer's prompt.

The plan's second audit raised three more points, which Mariusz decided the same day:

- M6-Q24, an output too large once rendered: rendering adds bytes (a zero-width space after each broken mention, an escape before each `/omnigrex` line) and a `github_comment` adds up to 4096 characters of its own text, so an output within 60,000 bytes can exceed GitHub's 65,536-byte body after the Planner's Turn has ended.
  Decided: `complete_stage` rejects such an output so the agent shortens it; GitHub's API has no Issue attachments, so Mariusz's suggested file fallback is not available.
- M6-Q25, the exact Issue body bound: the description holds the rendered output and a marker, and a new Issue also a "Planned in #N" line, so a 60,000-byte bound can still cut a plan near the limit, and today's bound counts characters, not bytes.
  Decided: the whole Issue body is inlined.
- M6-Q26, where the new actions may appear: `github_issue_description_update` and `github_issue_create` with a summary-only declaration would write the summary into the description or a new Issue (M6-Q20).
  Decided: no placement limit; the actions follow `github_comment`'s rules and publish the summary when there is no output.


## 5. Facts the design relies on

- An outcome that neither emits an event nor ends the Attempt passes Definition validation today: `validateOutcomes` (`internal/coordinator/definition/definition.go`) restricts only waiting and Human Handoff kinds, so the `idle` state of M6-Q17 can already occur.
- The single-activation queue keeps a waiting activation active (phase-two plan section 3.10), so a queued `implement` cannot start while the Planner waits for an answer.
- No outcome kind lists `PLANNER` as a declarer, and a Definition whose Profile's Role may not declare a Stage's outcome kind fails to load (decision 0080).
- The `PLANNER` Role Policy (`internal/role/policy.go`) has read and CI tools, `refresh_default_branch`, `comment_on_issue`, `complete_stage`, and file edits in a discarded workspace, and no clarification tools.
- The `issue` input inlines only `User` comments (`internal/provider/github/inputs.go`, decision 0091).
- `github_comment` caps the Definition's own text at 4096 characters (`internal/provider/github/github_comment.go`); agent text is appended quoted and the whole body is cut with a visible notice at 65,536 bytes (`comment_render.go`, `internal/github/signature.go`).
- The `issue` input cuts the Issue body at 8000 characters and keeps the newest whole comments that fit 16,000 characters (`internal/provider/github/inputs.go`).
- A Definition's outcome kind loads only if the provider lists it in its `Evidence` (`internal/coordinator/definition/definition.go` `unverifiableKinds`, `internal/provider/github/provider.go`).
- `docs/users/planning.md` says that Omnigrex 2.0 has no planning Stage.

## 6. Delivery

### 6.1 Slices

Slices merge to main one PR each.
Each slice's ATDD step writes its named scenarios first through the scenario driver of the phase-two plan (section 6.3 there), on the `memory` and `postgres` targets.

| Slice | Capability | Clauses | Depends on | ATDD scenarios | Size |
| --- | --- | --- | --- | --- | --- |
| P1 Stage output and `plan_published` | `complete_stage` output with byte limit, rejection, immutable record, and redaction; output never cut when published; `plan_published` kind with revision number and investigated commit, listed in the provider's `Evidence`; `PLANNER` declares `needs_human_input` and `blocked`, never `done`; Planner Role gains the clarification tools; `include_agent_output` shows the output; Markdown rendering of outputs; the `event` input carries the output; Planner guidance and `planner.md`; `CONTEXT.md` terms Stage output and plan revision | M6-Q1, Q3, Q4 (comment), Q5, Q6, Q7, Q19, Q20, Q21, Q22, Q24 | none | `planner-publishes-plan-as-comment`, `plan-revisions-numbered-with-investigated-commit`, `plan-output-over-limit-rejected`, `plan-published-without-output-rejected`, `non-planner-cannot-declare-plan-published`, `planner-asks-human-and-continues`, `stage-output-immutable-on-replay`, `reviewer-output-shown-by-action`, `output-redacted-by-default`, `output-too-large-once-rendered-rejected`, `planner-blocked-hands-off`, `planner-cannot-declare-done`, `planner-role-policy-grants-clarification-and-no-publication`, `output-renders-as-markdown-without-mentions-or-markers`, `summary-still-quoted`, `event-input-carries-output` | M |
| P2 Every comment in the `issue` input | All comments inlined with author and kind; budget and left-out count kept; Role guidance on requirements; resume context unchanged; whole Issue body inlined | M6-Q14, Q23, Q25 | none | `bot-and-omnigrex-comments-inlined-attributed`, `comment-budget-keeps-newest-and-counts-left-out`, `inlined-command-text-never-parsed`, `resume-context-stays-human-only`, `role-guidance-names-human-comments-as-requirements`, `long-plan-description-reaches-developer` (with a plan at the maximum size) | S |
| P3 `idle` state | `idle` indicator in `states:`, level-based projection, validation of distinctness; `CONTEXT.md` term | M6-Q17 | none | `idle-indicator-after-outcome-without-successor`, `idle-indicator-restored-after-removal`, `idle-indicator-cleared-when-stage-starts`, `idle-indicator-shared-with-status-rejected` | S |
| P4 Same-Issue planning | `github_issue_description_update`; `planned-development.yaml`; user and repository-owner documentation for planning, including the advice to replan only before `/omnigrex implement` and the comment-only snippet | M6-Q2, Q4, Q9, Q12, Q13, Q15, Q16, Q26 | P1, P2, P3 | `plan-replaces-description`, `human-edit-overwritten-by-plan`, `implement-command-starts-development-with-plan`, `implement-during-planning-waits-for-plan`, `replan-command-publishes-new-revision`, `replan-after-development-runs-between-stages`, `planning-budget-exhausted-hands-off`, `unauthorized-implement-ignored`, `plan-ready-indicator-and-continue-comment-after-plan`, `description-update-publishes-summary-without-output`, `plan-outcome-event-starts-development` (auto-chain) | M |
| P5 New-Issue planning | `github_issue_create` with idempotent retry and back-link; binding labels rejected in label actions; `planning.yaml` | M6-Q10, Q11, Q16, Q26 | P1, P2 | `plan-creates-new-issue-with-backlink`, `issue-create-retry-creates-one-issue`, `binding-label-in-label-action-rejected`, `new-issue-starts-development-when-human-binds`, `source-issue-stays-open`, `new-issue-title-prefix` | M |
| P6 Documentation and qualification | Remaining documentation review; Pi gate with a real Pi planning Turn that declares `plan_published` with an output; full gates including Microsandbox on the KVM host | M6-Q16, Q18 | P2, P4, P5 | Pi gate case `planning-publishes-plan` | S-M |

Ordering: P2 and P3 can run in parallel with P1; P4 needs P1, P2, and P3; P5 needs P1 and P2, whose body bound lets a long plan on the new Issue reach the Developer; P6 is last.
Each slice adds the `CONTEXT.md` terms it introduces.
Each of P4 and P5 is the acceptance test of its new action through its template (M6-Q16).

### 6.2 Delivery process

Every slice follows the delivery process of the phase-two plan (section 7 there):

1. Its own worktree and branch, cut from main.
2. An ATDD step: a test subagent writes the slice's scenarios from this plan, not from code, confirms they fail for the expected reason, and commits them as the reference for the integrity review.
3. An implementation step that does not edit the ATDD tests and stops to report if it believes one is wrong.
4. Two independent reviews in parallel: integrity (test gaming, tampering, weakened assertions) and correctness (against section 2 of this plan, clause by clause, and the decisions).
5. Fix rounds until neither review reports an important finding; after three rounds with important findings, the orchestrator stops and asks Mariusz.
6. A PR to main, squash-merged after CI passes and Mariusz approves it, unless he has given a fresh go-ahead for unattended slices (M6-Q18); no force pushes and no agent co-author lines.

Correctness reviewers receive section 2 as the approved record and check the slice against every clause it lists, so that no approved clause is condensed away.

## 7. Decision records

This plan comes with these records:

- [0092: Build the Planner from generic Stage primitives](../decisions/0092-build-the-planner-from-generic-stage-primitives.md): M6-Q1 to Q3, Q5 to Q7, Q9, Q12, Q13, Q15, Q21, and Q22; amends decision 0080 (the Stage output, `plan_published`, the Planner's declarer rights, and the `omnigrex_event` that passes the output) and decision 0086 (the `event` input carries the output).
- [0093: Show a Stage output on GitHub through Definition actions](../decisions/0093-show-a-stage-output-on-github-through-definition-actions.md): M6-Q4, Q10, Q11, Q16, Q19, Q20, Q24, and Q26; amends decision 0080 (outputs render as Markdown and are published whole, and `include_agent_output` shows the output) and decision 0083 (the action context carries the output, and `include_agent_output` shows it).
- [0094: Inline every Issue comment with its author and kind](../decisions/0094-inline-every-issue-comment-with-its-author-and-kind.md): M6-Q14, Q23, and Q25; supersedes the comment filter clause and the Issue body bound of decision 0091.
- [0095: Show an idle Attempt through its own indicator](../decisions/0095-show-an-idle-attempt-through-its-own-indicator.md): M6-Q17; amends decisions 0083 and 0089.

Mariusz accepted the records with this plan on 2026-12-15.
Slice P5 added one more accepted record:

- [0096: Let a provider action kind own its options and know its try](../decisions/0096-let-a-provider-action-kind-own-its-options-and-know-its-try.md): the options of `github_issue_create` and its idempotent retry; extends decision 0083.

## 8. Out of scope

- Agent-to-agent questions and reply routing (M6-Q3); the phase-two plan deferred reply routing to the Planner milestone, and M6-Q3 moves it beyond M6.
- Auto-starting a Workflow on a created Issue (M6-Q10).
- Closing the source Issue (M6-Q11).
- Per-trigger input mappings and a `stage_output` input (M6-Q13).
- Enforcing when replanning may run (M6-Q15).
- Issue #166, a Developer returning evidence to the Planner (M6-Q15).
- Moving a Work Item to another Issue (M6-Q10).
