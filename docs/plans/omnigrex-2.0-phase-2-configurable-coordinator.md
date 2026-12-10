# Omnigrex 2.0 phase two: configurable Workflow coordinator

## Document status

This is a proposed plan; execution is authorized slice by slice under the delivery process in section 7.
It does not authorize production deployment, release tags, or deletion of existing deployment state; those stay with Mariusz.
It builds on the [phase-one execution-platform plan](omnigrex-2.0-phase-1-execution-platform.md), which explains the overall Omnigrex 2.0 direction.
Design decisions Q1-Q28 were settled with Mariusz in a design review before phase-one implementation started; this document cites them as "(Q7)".
It records the chosen options only.
Section 3 states every clause of the approved answers; the decision index in section 2 is a summary and never the reference for a slice.
A clause audit on 2026-12-10 found approved clauses that the first version of this plan had condensed away, so they were never built; section 3 restores them, and slices V8-V11 and F2d implement them.
The Planner is deliberately not designed here; it is milestone M6 with its own design review.
This file under `docs/plans/` is the authoritative copy of the phase-two plan.

## 1. Context and scope

Phase one extracts durable Agent Turn execution and a generic MCP gateway while the legacy code-defined coordinator keeps running on PostgreSQL.
Phase two replaces that legacy coordinator with the first configurable Workflow coordinator by hard cutover (Q1).
It starts only after phase one passes all of its gates on main; a production release of phase one is not required first (Q27).

The first release implements the core loop (Q2):

- A Developer Stage that opens one Change Proposal.
- A CI gate implemented as a non-agent Stage.
- A Reviewer Stage with native review.
- Change loops for CI repair and requested changes, each bounded by limits.
- Human clarification on the Issue, continuing in the same Agent Session.
- Human Handoff and resumption.

The Planner is milestone M6 and is excluded from the first release.
It covers plan publication, implementation authorization, and agent-to-agent reply routing.
The originating Omnigrex 2.0 idea changes legacy planning semantics rather than merely configuring them:

- A successful plan would trigger development directly, removing today's exact human implementation authorization.
- The Planner's output would replace the Issue description, losing the human-authored original request as the durable source.
- Planner question loops would route agent questions and answers through comments between agents, which needs its own authority and loop rules.

Each is a product change with authority implications, so the Planner gets its own design review before M6.
Until then the coordinator has no planning Stage, and the legacy planning tools are deleted with the legacy coordinator (Q26).

Phase one already provides the pieces this phase builds on:

- A neutral execution platform with durable Turn requests, execution-result checkpoints, and registered result-ready delivery.
- A generic MCP gateway with explicit compiled grants, a neutral ledger, and per-tool hooks.
- Reusable GitHub capability providers and a reusable clarification group with a bound channel port (Q26).
- Platform conformance suites on memory and PostgreSQL.

## 2. Decision index

| Q | Decision |
| --- | --- |
| Q1 | The configurable coordinator replaces the legacy coordinator by hard cutover; both never run in one installation. |
| Q2 | The first release is the core loop first, with CI gating as a non-agent Stage; the Planner waits for M6. |
| Q3 | Definitions are repository-only, strict YAML with `version: 1`, one file per Workflow in `.omnigrex/workflows/<name>.yaml`. |
| Q4 | Stages are activated only by explicit triggers: `omnigrex_event` signals and the supported GitHub human triggers; there is no successor graph. |
| Q5 | Agents finish a Stage with the generic `complete_stage(outcome, summary)` tool; named outcomes with their own descriptions guide the agent and map to built-in outcome kinds with verified evidence contracts. |
| Q6 | A Work Item is identified only by a GitHub Issue. |
| Q7 | Definitions follow the Agent Profile loader rules and are validated against a published JSON Schema. |
| Q8 | Each Attempt records a Definition snapshot (canonical JSON, content hash, source commit) in a content-addressed table. |
| Q9 | A Work Item binds to a Workflow through the built-in `omnigrex:workflow:<name>` label from a write-or-above actor until the Workflow ends; a conflicting binding label is rejected. |
| Q10 | The only non-agent Stage kind is `github_checks`, with outcomes `passed`, `failed`, and `timed_out`, configured check selection and deadline, and polling as today. |
| Q11 | Attempts start with the built-in `workflow.started` event; per-Stage `max_activations_per_attempt` counts only agent-declared outcomes; infrastructure retries have a deployment-owned limit. |
| Q12 | Human Handoff and COMPLETED are built-in states; `omnigrex:run` resumes the interrupted activation in a new Attempt; `reactivates: true` triggers may restart elsewhere; Issue close ends, reopen leaves dormant. |
| Q13 | Clarification uses the integration-neutral clarification domain (decision 0055) with a GitHub adapter only; configuration can attach visible actions to the waiting state. |
| Q14 | Actions are `omnigrex_event`, `github_label_add`, `github_label_remove`, and `github_comment` (a template, optionally followed by the outcome summary), executed as ordered durable effect jobs; exhaustion escalates to Human Handoff unless `ignore_failure`. |
| Q15 | One active activation per Work Item, a FIFO queue, supersession of a queued same-Stage request, and stale-revision rejection at dequeue. |
| Q16 | Labels and `/omnigrex` commands on the Issue or its Change Proposal, human reviews, and pushes are triggers with a per-trigger actor policy defaulting to write-or-above; Omnigrex-authored events are ignored; self-authored triggers stay possible later. |
| Q17 | Stage inputs come from a fixed source set (Issue body and comments, the triggering comment, the review with its inline comments, the triggering event payload, the bound revision, and literal values), render bounded on top of Role and Profile instructions, and leave the rest to MCP; missing required inputs fail validation. |
| Q18 | A Definition may give each kind several named outcomes with their own descriptions; outcomes are checked against Role authority; summaries are bounded, sanitized, and never parsed as commands; every event carries source activation and Stage provenance. |
| Q19 | Agent Stages bind a named Profile from the same commit with Role and tools from Role Policy; the coordinator owns states and adapters project them, with hooks for one-off effects. |
| Q20 | A Work Item has at most one active Change Proposal, created through `open_pr` and associated as today. |
| Q21 | Persistence starts from a clean schema baseline with fresh-install cutover, provider-neutral tables, and platform tables keyed by an opaque owner. |
| Q22 | One Participant per (Workflow, Profile); its Agent Session continues across Stages and Attempts; Stage Assignments and Assignment Generations are dropped. |
| Q23 | The coordinator runs fully in memory with its own repositories; portable scenarios and a legacy-equivalent template prove parity. |
| Q24 | Milestones M0-M6, released only at M5; the approved delivery plan later replaced M1-M4 with the vertical slices of section 6.4. |
| Q25 | Phase two is developed on a long-lived integration branch with slice PRs into it and one PR to main. |
| Q26 | Clarification tools live in the reusable MCP group; planning tools stay legacy-Workflow tools and are deleted with the legacy coordinator. |
| Q27 | Phase one goes first; phase two starts once phase one passes all gates on main; a production release is not required. |
| Q28 | An outcome with `ends_attempt: true` moves the Attempt to COMPLETED, where only `omnigrex:run` and triggers marked `reactivates` start new work. |

## 3. Decisions

### 3.1 Definitions

- Definitions are repository-owned only; there are no deployment-level Definitions in this phase (Q3).
- Each Workflow is one strict YAML file `.omnigrex/workflows/<name>.yaml` with `version: 1`; the file name is the Workflow name (Q3).
- Loading follows the Agent Profile loader rules in `internal/agentprofile/loader.go`: exact default-branch commit, strict decoding with unknown keys rejected, a size limit, and whole-load failure when any file is invalid (Q7).
- A JSON Schema for `version: 1` is published and generated from the code registries, so the schema and the validator cannot drift (Q7).
- The strict validator rejects any construct that a merged slice does not yet implement, so a partial feature is never silently ignored.
- At Attempt start the coordinator stores a snapshot of the Definition as canonical JSON with its content hash and source commit in a content-addressed table (Q8).
- The snapshot table is modeled on `runtime_profile_contracts` and the review-policy snapshot; every activation in the Attempt uses that snapshot, even if the default branch changes (Q8).
- A Work Item is bound to a Workflow by the built-in label `omnigrex:workflow:<name>` added by an actor with write or higher permission (Q9).
- The first binding label binds the Work Item to that Workflow until the Workflow ends (Q9).
- A second, different binding label on an already-bound Work Item is rejected and reported, never used to switch Workflows silently (Q9).
- The Workflow ends when the Issue is closed; once it is reopened, a binding label from a write-or-above actor binds the Work Item again, to the same or a different Workflow (Q9, Q12).
- Configurable eligibility triggers, such as a UI or REST call that binds a Work Item, come later (Q9).

### 3.2 Work Items and Change Proposals

- The Work Item identity is a GitHub Issue only; Pull-Request-rooted Work Items are out of scope (Q6).
- A Work Item has at most one active Change Proposal, created by the agent through `open_pr` and associated with the Work Item as today (Q20).

### 3.3 Stages

- An agent Stage binds a named Agent Profile loaded from the same commit as the Definition (Q19).
- The Role comes from the Profile, and the tool grant comes from the current Role Policy; a Stage cannot narrow or widen the grant (Q19).
- The single non-agent Stage kind is `github_checks`, with outcomes `passed`, `failed`, and `timed_out` (Q10).
- Its Stage configuration selects the checks and sets the deadline; evaluation polls as the current CI admission does (Q10).
- Stage kinds live in a registry with one file per kind.

### 3.4 Signaling between Stages

- Stages are connected only through explicit `omnigrex_event` actions and `omnigrex_event` triggers; the engine has no built-in successor graph (Q4).
- An emitted event is committed atomically with the result consumption that produced it (Q4).
- Each event carries its payload, revision references, a deduplication identity, and the source activation and Stage provenance (Q18).
- Validation flags events that are subscribed but never emitted by any Stage or built-in.
- Event loops are bounded by the Stage activation budgets in section 3.9, not by graph analysis.

### 3.5 Human triggers

- Supported GitHub triggers are `github_label` (added, edge-triggered, consumed after activation), `github_command` (`/omnigrex <name>` on the first line of a new comment), `github_pull_request_review` (carrying `commit_id`), and `github_push` (Q4, Q16).
- `github_label` and `github_command` fire on the Issue or on its Change Proposal, as the trigger selects (Q16).
- Each trigger has an actor policy that defaults to write-or-above, which also closes today's `omnigrex:run` actor-check gap (Q16).
- Events authored by Omnigrex's own GitHub Apps are ignored as triggers (Q16).
- Trigger identity and actor checks are designed so self-authored triggers can be added later without a format change (Q16).

### 3.6 Inputs

- Stage inputs come from a fixed, code-defined source set (Q17):
  - the Issue body and comments, bounded;
  - the triggering comment, such as the text that follows `/omnigrex <name>`;
  - the review with its inline comments, for a `github_pull_request_review` trigger;
  - the payload of the triggering `omnigrex_event`, meaning the producing outcome's summary;
  - the bound revision and the current Change Proposal reference;
  - literal values written in the Definition.
- A redirect trigger's inputs come from the trigger, such as the triggering comment or the Change Proposal, or from literals (Q11).
- An input may carry its own prefix text that introduces it in the prompt, and may be marked optional, so a trigger that cannot supply it does not fail validation (decided 2026-12-10).
- Stage instructions render on top of Role and Profile instructions; rendering is bounded in size (Q17).
- Anything larger or more dynamic is retrieved by the agent through MCP tools rather than inlined (Q17).
- A required input that a subscribed trigger cannot provide fails Definition validation (Q17).

### 3.7 Outcomes

- Agents complete a Stage with the generic `complete_stage(outcome, summary)` MCP tool (Q5).
- A Definition may give each kind several named outcomes, each with its own description; the prompt lists every outcome of the Stage with its description, so custom names and descriptions guide the agent (Q5, Q18).
- Each named outcome maps to one outcome kind: `change_proposal_published`, `review_approved`, `review_changes_requested`, `needs_human_input`, `blocked`, or `done` (Q5).
- Each kind has a verified evidence contract: for example, `change_proposal_published` needs the associated Change Proposal at the published head, and the review kinds need a native review on the current head by Reviewer authority (Q5).
- The coordinator validates that the Turn's Role may declare the outcome kind; a Developer cannot declare a review outcome (Q18).
- `needs_human_input` requires a durable clarification request made through the clarification group (Q13, Q18).
- The summary is bounded and sanitized when it is accepted, and it is never parsed as a command or trigger (Q18).
- Sanitizing means that a summary published on GitHub cannot mention people or teams, cannot form an `/omnigrex` command line, and renders as quoted text.
- An outcome with `ends_attempt: true` moves the Attempt to COMPLETED (Q28).
- Outcome kinds live in a registry with one file per kind.

### 3.8 Actions

- Supported actions are `omnigrex_event`, `github_label_add`, `github_label_remove`, and `github_comment` (Q14).
- `github_comment` is a template, optionally followed by the outcome summary (`include_agent_output`), which is never parsed as a command (Q14).
- In `on_handoff`, `github_comment` may also include the built-in Human Handoff cause, so a Handoff without an agent summary, such as an exhausted budget or a failed action, is still explained on GitHub (decided 2026-12-10).
- Label and comment actions act on the Issue or on its Change Proposal, as the action selects (decided 2026-12-10).
- An outcome's or hook's actions run as ordered durable effect jobs with deterministic idempotency keys and bounded retries (Q14).
- Retry exhaustion escalates the Work Item to Human Handoff unless the action sets `ignore_failure: true` (Q14).
- Action kinds live in a registry with one file per kind.

### 3.9 Scheduling and budgets

- At most one activation per Work Item is active; further accepted requests wait in a FIFO queue (Q15).
- A newly queued request for a Stage supersedes an older queued request for the same Stage (Q15).
- A queued request whose revision references are no longer current is rejected at dequeue (Q15).
- Every Attempt begins with the built-in `workflow.started` event; budgets are scoped to the Attempt (Q11).
- `max_activations_per_attempt` limits each Stage and counts only activations that ended in an agent-declared outcome (Q11).
- Infrastructure failures are retried under a deployment-owned limit that does not consume Stage budgets (Q11).
- Limit exhaustion moves the Work Item to Human Handoff (Q11, Q12).

### 3.10 Human interaction

- Human Handoff and COMPLETED are built-in coordinator states (Q12, Q28).
- `omnigrex:run` from Human Handoff resumes the interrupted activation in a new Attempt (Q12).
- In COMPLETED, no new Stage activations start except through `omnigrex:run` and triggers marked `reactivates` (Q28).
- `omnigrex:run` on a COMPLETED Attempt starts a new Attempt with fresh budgets and the built-in `workflow.started` event, from the snapshot of the default branch's Definition at that time (Q12, Q28).
- A trigger marked `reactivates: true` may start a new Attempt at its own Stage while the Work Item is in Human Handoff or COMPLETED; other triggers are ignored outside an active Attempt (Q12).
- Closing the Issue ends the Workflow and stops active work; reopening it leaves the Workflow dormant until a human starts it (Q12).
- Clarification uses the integration-neutral clarification domain from decision 0055, with only a GitHub adapter in this phase (Q13).
- A Turn that declares a `needs_human_input` outcome ends, but its activation does not: the activation stays active while it waits, so the Work Item keeps at most one active activation, and no Turn runs (Q13, Q15).
- An accepted answer continues the waiting activation in a new Turn of the same Participant and Agent Session with the answer as input; a continuation is no new activation, so it consumes no Stage budget and is not refused by the once-per-Stage bound (Q11, Q22).
- Only a `User` with write, maintain, or admin permission answers; a command from a bot, an App, Omnigrex itself, or an actor below write is ignored with no receipt (Q16).
- While an activation waits, the Issue shows `omnigrex:waiting-for-input`, projected level-based beside the Stage status label (Q19).
- Configuration can attach visible actions, labels and comments, to the waiting state: they are the actions of a `needs_human_input` outcome and run when the activation starts waiting; `omnigrex_event` actions stay forbidden there (Q13).

### 3.11 Presentation

- The coordinator owns the states; integration adapters project them level-based, following the decision 0069 approach (Q19).
- An optional Stage status label is kept mutually exclusive with the other Stage status labels (Q19).
- Label names can be overridden in an optional repository-wide GitHub settings file; there are no repository-wide default hook actions (Q19).
- One-off effects use hooks: `on_start`, outcome actions, `on_handoff`, `on_cancel`, and `on_limit_exhausted` (Q19).

### 3.12 Participants and Sessions

- There is one Participant per (Workflow, Agent Profile); its Agent Session continues across Stages and Attempts (Q22).
- Stages reusing one Profile, such as `development` and `review_fix`, therefore continue in the same Agent Session (Q22).
- Stage Assignments and Assignment Generations are dropped (Q22).

### 3.13 Persistence

- Phase two starts from a clean schema baseline, following the decision 0024 precedent, with a fresh-install cutover (Q21).
- Coordinator tables are provider-neutral; platform tables are keyed by an opaque owner rather than by Workflow (Q21).
- No migration path from legacy Workflows exists; operators follow the fresh-install procedure written in F2 (Q1, Q21).

## 4. Illustrative legacy-equivalent Definition

The sketch below is illustrative only and is not the schema; the published JSON Schema is authoritative.
It mirrors today's Developer, CI repair, and Review Cycle behavior with limits of 3.

```yaml
# Illustrative only - not the schema.
version: 1
stages:
  development:
    profile: developer
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions: [{ omnigrex_event: proposal.published }]
      needs_input: { kind: needs_human_input }
      blocked: { kind: blocked }
  ci:
    kind: github_checks
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    checks: required
    deadline: 60m
    outcomes:
      passed: { actions: [{ omnigrex_event: ci.passed }] }
      failed: { actions: [{ omnigrex_event: ci.failed }] }
      # timed_out handling is fixed in V4 against the ci-timeout golden.
  ci_fix:
    profile: developer # same Participant and Agent Session as development
    max_activations_per_attempt: 3
    triggers: [{ omnigrex_event: ci.failed }]
    outcomes:
      published:
        kind: change_proposal_published
        actions: [{ omnigrex_event: fix.published }]
  review:
    profile: reviewer
    max_activations_per_attempt: 3
    triggers: [{ omnigrex_event: ci.passed }]
    outcomes:
      approved: { kind: review_approved, ends_attempt: true }
      changes_requested:
        kind: review_changes_requested
        actions: [{ omnigrex_event: review.changes_requested }]
  review_fix:
    profile: developer
    max_activations_per_attempt: 3
    triggers: [{ omnigrex_event: review.changes_requested }]
    outcomes:
      published:
        kind: change_proposal_published
        actions: [{ omnigrex_event: fix.published }]
```

## 5. Facts the design relies on

These facts come from exploring the repository at the phase-one baseline.

- `workflows` rows are keyed by Issue; there is no Definition identity or Definition version per Attempt.
- The Agent Profile and review-policy loaders already read an exact default-branch commit with strict decoding and whole-load failure.
- Deployment configuration is environment-only; there is no deployment configuration file to host Definitions.
- Role Policies are code-defined in `internal/role` and remain the authority bound.
- Webhook deliveries are deduplicated and ordered durably before processing.
- The durable job queue with leases is reusable for coordinator effects and activations.
- CI status is polled, not driven by check webhooks.
- `omnigrex:run` does not check the actor's repository permission today.
- Comments whose author type is not `User` are never treated as commands or answers.

## 6. Delivery

### 6.1 Ordering and branches

- Phase one goes first, merged to main slice by slice through PRs from separate worktrees (Q27).
- Phase two starts once phase one passes all of its gates on main, including the Pi and Microsandbox gates on the KVM qualification host (Q27).
- Phase two is developed on a long-lived integration branch `omnigrex-2.0` cut from main (Q25).
- Each slice is a branch in its own worktree with a PR into `omnigrex-2.0`; CI runs on every PR through `.github/workflows/ci.yaml`.
- Fixes on main are merged into `omnigrex-2.0` often; the integration branch is never force-pushed or rebased.
- One PR from `omnigrex-2.0` to main delivers milestone M5 (the cutover) after the last slice passes the full gate list.
- Q24 settled the milestones M0-M6; the approved delivery plan then replaced the horizontal milestones M1-M4 with the vertical slices below, and M6 Planner remains a later milestone.
- Legacy code and schema are removed on the integration branch in F1, right after the F0b baseline is captured.
- F1 is split into F1a and F1b: F1a decouples the surviving components while the legacy coordinator still runs and every gate stays unchanged, then F1b deletes the legacy code and schema.

### 6.2 Slice shape

Two horizontal foundations, the scenario driver and the clean schema, cannot be thin.
Every other slice is vertical: Definition, coordinator, memory and PostgreSQL repositories, GitHub adapter, and platform.
Each slice's ATDD step writes its named scenarios first.
Baseline scenarios are compared with the legacy golden transcripts; new scenarios run only on the configurable coordinator.

### 6.3 Scenario driver

The scenario driver is built in F0a and used by every slice.

- Events in: signed webhook deliveries through the real `internal/github/webhook` handler, clock advances, check-run changes, and default-branch commits changing `.omnigrex/**`.
- Effects out: a semantic projection of fake GitHub state (labels, comments classified by marker, PRs, reviews), an ordered mutation log, and Turn admissions as (Profile, Role, Stage, input digest).
- Scenarios never assert private reducer events or table layout.
- Fake GitHub is a stateful in-memory model behind `httptest`, reachable because `github.NewAPIClient` in `internal/github/api.go` accepts a base URL.
- It serves contents at an exact commit, Issues, labels, comments, PRs, reviews, check runs, and tokens, and emits webhooks for its own mutations, including bot-authored ones.
- A scripted agent replaces Pi as a runtime backend and issues scripted MCP calls through the real gateway with the Turn's real grant.
- Scenarios use an intent vocabulary bound per target: legacy terminal tools on `legacy`, `open_pr` plus `complete_stage` on the new targets.
- Targets:
  - `legacy`: real PostgreSQL with the legacy composition; it lives only until F1 and is preserved by the tag `phase2-legacy-baseline`.
  - `memory`: the configurable coordinator with memory repositories and fake platform ports; unit tier.
  - `postgres`: the configurable coordinator on PostgreSQL with the real platform and gateway; integration tier, with its package added to `ci.yaml`.
- Stepping is deterministic: the driver runs `Processor.ProcessNext` and the job workers until quiescent, without sleeps.
- The baseline is a set of golden transcripts in `testdata/baseline/` plus a reviewed divergence map.
- The divergence map starts with the binding label versus `omnigrex:run`, comment text, and the `omnigrex:run` actor-check gap.
- There are no pre-registered skipped scenarios; each slice adds its own scenarios in its ATDD step, so merged tests are never skipped.

### 6.4 Slices

| Slice | Capability | Decisions | Depends on | ATDD scenarios (baseline / new) | Size |
| --- | --- | --- | --- | --- | --- |
| F0a Scenario driver | DSL, fake GitHub, scripted runtime, `memory` target with fake platform, worker stepping hooks | Q23 | phase one passing all gates on main | driver self-tests: a replayed delivery leaves the effect log unchanged | M |
| F0b Legacy baseline | `legacy` target; goldens for every Q23 scenario; divergence map | Q23, Q27 | F0a | all Q23 scenarios recorded on `legacy` | M |
| F1a Decouple surviving components | While the legacy coordinator still runs, rebind the components that survive F1b: the GitHub and clarification MCP groups, doctor and preflight, the Pi diagnostic fixture, and webhook intake behind a coordinator port | Q21, Q26 | F0b | every existing gate stays unchanged and green; dependency tests that the surviving components no longer import legacy packages | L |
| F1b Legacy removal and clean schema | New `000001_baseline.sql` replacing current migrations; platform tables keyed by opaque owner; legacy coordinator, reducer, Store policy, planning tools, legacy result consumer, `internal/workflow`, `internal/workflowaction`, and `internal/mcp/legacyworkflow` deleted; coordinator stub wired; `internal/collaboration` and clarification tools kept; Pi workflow and recovery gates re-pointed to a test coordinator | Q21, Q22, Q25, Q26 | F1a | new: `unbound-issue-labeled-no-effects`; platform conformance on PostgreSQL with a non-Workflow owner; a database with legacy migration history is rejected; Pi gate assertion map reviewed | L |
| V1 Walking skeleton | Commit `.omnigrex/workflows/x.yaml` with one `development` Stage, add `omnigrex:workflow:x`, get a Developer Turn that opens a PR and completes the Attempt | Q3, Q5 (`complete_stage`, `change_proposal_published`), Q6, Q7, Q8, Q9, Q11 (`workflow.started`), Q15 (single activation), Q16 (self-authored ignored), Q17, Q19 (Profile binding, COMPLETED projection), Q20, Q22, Q28 | F0a (memory part), F1b (postgres part) | baseline: `activation-to-pr`, `duplicate-binding-delivery`; new: `binding-by-read-only-actor-ignored`, `invalid-definition-no-activation`, `conflicting-binding-labels-rejected`, `definition-change-mid-attempt-uses-snapshot`; Pi gate accepts `complete_stage` | L |
| V2 Chaining, actions, review approval | `development` to `review` via `omnigrex_event`; Reviewer approves; configured labels and comments applied | Q4, Q5 (`review_approved`, Role authority), Q14 (label and comment actions as effect jobs), Q17 (event payload input), Q18 (provenance), Q19 (`on_start`, outcome hooks, Stage status label, GitHub settings file) | V1 | baseline: `review-approve`; new: `custom-two-stage-chain-via-event`, `outcome-label-actions-ordered-idempotent`, `role-cannot-declare-review-outcome` | M-L |
| V3 Change loop, limits, Human Handoff | `review_fix` loop reusing the Developer Session; limit exhaustion to Human Handoff | Q5 (`review_changes_requested`), Q11 (budgets), Q12, Q14 (effect exhaustion), Q19 (`on_handoff`, `on_limit_exhausted`), Q22 | V2 | baseline: `changes-requested-loop`, `review-limit-exhausted-handoff`; new: `effect-failure-exhausted-handoff` | M |
| V4 CI gate | `github_checks` Stage gating review with a `ci_fix` repair loop | Q10, Q11 | V2 | baseline: `ci-pass-then-review`, `ci-fail-repair-limit`, `ci-timeout` | M |
| V5 Human triggers, queue, resume | Labels, `/omnigrex` commands, PR reviews, and pushes drive Stages; `omnigrex:run` resumes Human Handoff; redirect | Q4, Q11, Q12, Q15, Q16 | V3 | baseline: `stale-review-on-push`, `handoff-and-resume`; new: `redirect-reactivation`, `unauthorized-command-ignored`, `queued-same-stage-superseded` | M-L |
| V6 Clarification | An agent asks a human on the Issue and continues with the answer | Q13, Q18 (`needs_human_input`), Q26 | V1 (projection from V2) | baseline: `clarification-round-trip`, `non-user-comment-not-an-answer` | M |
| V7 Lifecycle robustness | Issue close mid-activity stops cleanly; reopen stays dormant; `blocked`, `done`, `ignore_failure`; infrastructure retry limit | Q5, Q11, Q12, Q14 | V2 | baseline: `closure-mid-activity`, `blocked-outcome-handoff`, `infra-retry-limit`; new: `reopen-dormant` | M |
| F2 Template, cutover, docs | Legacy-equivalent template passes every baseline golden; final JSON Schema; migration squash; fresh-install procedure; decision records; `CONTEXT.md`; live Pi gates | Q1, Q7, Q27 | V1-V7 | parity suite: the template against every golden, with only reviewed divergence-map entries | M |
| V8 Outcome guidance and published output | Outcome descriptions in the prompt; `github_comment` followed by the sanitized outcome summary or the Human Handoff cause; label and comment actions on the waiting state | Q5, Q13, Q14, Q18 | F2 | new: `outcome-descriptions-in-prompt`, `outcome-summary-in-comment`, `blocked-summary-and-cause-on-handoff`, `limit-exhausted-cause-on-handoff`, `published-summary-cannot-mention-or-command`, `waiting-state-actions` | M |
| V9 Complete Stage inputs | Issue body and comments inlined bounded; the triggering comment; the review with its inline comments; literal values; per-input prefix and optional inputs; redirect inputs | Q11, Q17 | V8 | new: `issue-body-and-comments-inlined-bounded`, `command-text-reaches-turn`, `review-with-inline-comments-reaches-turn`, `literal-input`, `optional-input-not-supplied`, `required-input-not-supplied-rejected` | M |
| V10 Change Proposal triggers and actions | `github_label` and `github_command` on the Change Proposal; label and comment actions on the Change Proposal | Q16 | V9 | new: `label-on-change-proposal-starts-stage`, `command-on-change-proposal-starts-stage`, `unauthorized-command-on-change-proposal-ignored`, `actions-on-change-proposal` | M |
| V11 Lifecycle completeness | `omnigrex:run` on COMPLETED starts a new Attempt; the binding ends with the Workflow and a reopened Issue can bind again; the decision 0074 safety Human Handoff when result delivery is exhausted | Q9, Q12, Q28, decision 0074 | F2 | new: `run-on-completed-starts-new-attempt`, `rebind-after-reopen`, `delivery-exhaustion-safety-handoff` | M |
| F2d Hygiene | `omnigrex doctor` resolves Agent Profiles by name and validates Definitions, without the `review-policy.yaml` check; `request_review`, `get_handoff`, and the Handoffs port removed with a record superseding decision 0004; dead `StepBudgetExhausted` removed; collaboration persistence made provider-neutral | Q10, Q13, Q19, Q21 | F2 | doctor: several Profiles per Role accepted, an invalid Definition reported, no review-policy check; no MCP group offers `request_review` or `get_handoff`; collaboration conformance on memory and PostgreSQL | M |

F2 was delivered as F2a (the template and the parity suite), F2b (removal of the test-only coordinator and cleanup), and F2c (decision records, `CONTEXT.md`, and the fresh-install procedure).
V8-V11 and F2d implement the approved clauses that the 2026-12-10 clause audit found missing; the M5 PR to main follows them.

### 6.5 Ordering and conflict control

- Ordering: F0a, then F0b, then F1a, then F1b; the memory part of V1 runs in parallel with F1a and F1b.
- Then V1, then V2, then V3, V4, V6, and V7 in parallel; V5 follows V3; F2 follows V1-V7.
- After F2, V8, V11, and F2d run in parallel; V9 follows V8 and V10 follows V9, because they extend the same Definition, trigger, and prompt code; M5 follows all of them.
- Stage kinds, triggers, actions, and outcome kinds live in registries with one file per kind, so parallel slices add files instead of editing shared switches.
- The JSON Schema is generated from the registries.
- Each slice uses its own migration number range on the integration branch; F2 squashes them into the baseline.
- Fixes on main are merged into the integration branch often.

### 6.6 Implementation notes

- V4 restores CI evaluation from `internal/agentturn/review_admission.go` and polling from `internal/store/review_admission.go`, together with their unit tests, from the tag `phase2-legacy-baseline`; F1b deletes them because nothing reachable calls them once the legacy coordinator is gone, and the deadcode gate stays strict.
- Pi gates between F1b and V1: the Pi workflow and recovery gates (Docker and Microsandbox) are built from tests that drive the legacy coordinator.
  F1b rewrites them to drive the real platform and Pi runtime on PostgreSQL through a test-only coordinator with a non-Workflow owner, the same kind of coordinator the PostgreSQL platform conformance suite needs.
  Every platform assertion stays: Session continuity, the recovery matrix, retained state, mutation reconciliation, and slow bootstrap.
  Legacy business assertions are covered by the F0b goldens, and F1b records a reviewed map from each removed assertion to where it now lives.
  V1 then rewires the gates to the configurable coordinator.
  No gate is paused, skipped, or narrowed between F1b and V1.
  V1 moves the Developer paths that its one Stage expresses: the main-loop Developer, `no-pr-target`, slow bootstrap, the step-budget gates with the limit as the Developer Profile's `max_steps`, and the Developer Turn of the protected-state gate.
  Each of these Developer Turns that is not stopped by its budget ends with `complete_stage`.
  The paths that need Stages or tools V1 does not compose stay on the test-only coordinator, unchanged and not narrowed.
  V2 moves the main-loop Reviewer.
  The `default-branch-refresh` Reviewer stays on the test-only coordinator with the gate's second Developer Turn, until V5 or V7 as explained below.
  V6 moves the clarification gates `clarification` and `clarification-large-history` and the recovery mode `clarification-restart`: each waiting activation continues in a new Turn of the same Participant and Agent Session once the maintainer's answer arrives as an Issue comment webhook.
  V3 moves the paths whose expected end is a Human Handoff: the step-budget gates require the Human Handoff of limits 1 and 3 and the completion of limit 5, and `interrupted-publication-capture` requires the Human Handoff of its unreconciled mutations.
  `default-branch-refresh` needs neither V3 nor V6 alone: its source Developer Turn declares no outcome, so its second Developer Turn is a successor after a Human Handoff, which V5's resumption or V7's `done` outcome expresses, and it stays on the test-only coordinator until then.
  V7 moves the rest of the recovery matrix, including `post-publication-cleanup` and `lost-terminal-mutation-response`, whose recovered Turns end in a successor Turn or need no Human Handoff.
  The successor Turn of the execution faults and `startup-timeout` is the coordinator's infrastructure retry of the recovered Turn, in the same activation, Participant, and Agent Session; `concurrent-turns` binds two Issues, so two Work Items; `lost-terminal-mutation-response` reconciles the Reviewer's lost `submit_review` because the recovered Turn's scope carries its Change Proposal at the pinned head (decision 0077).
  V7 also moves `default-branch-refresh`: its `long-idle` source Stage ends with an outcome of kind `done`, whose event activates the refresh Stage in the same Developer Participant and Session, and the review Stage follows.
  After V7 the configurable coordinator drives every Pi gate path; the test-only coordinator remains only as fixture plumbing of the gates (the MCP gateway composition, execution expiry, and the owner restart of the restart modes) until F2 deletes it.
  `internal/store/testdata/pi-gate-assertion-map.md` records which coordinator drives each path.
  F2 deletes `internal/store/testcoordinator` and re-homes that plumbing onto the production composition: the gates compose the MCP gateway from `coordinator.Capabilities`, which `cmd/omnigrex` serves, bind executions and mutation recoveries through `store.CoordinatorExecutions`, register only the coordinator's result route, expire an execution's leases with the store suite's own fixture, and restart by composing a fresh process that serves the same Work Item owner from the persisted repositories.
- V5 extends webhook normalization in `internal/github/webhook/normalize.go` with `issue_comment` and `push`.
- V1's Definition loader follows `internal/agentprofile/loader.go`.

## 7. Delivery process

Every slice in both phases follows these steps.

1. **Worktree and branch.**
   Each slice gets its own git worktree and branch, cut from main in phase one or from the `omnigrex-2.0` integration branch in phase two.
2. **ATDD step.**
   Phase two always has this step; phase one has it only where its slice table says so.
   A test subagent writes high-level acceptance tests from the plan, not from code: events in, observable effects and Turn admissions out, through the scenario driver or the slice's named test harness.
   It runs them and confirms they fail for the expected reason (missing behavior, not compilation noise or broken fixtures), and records the failing output.
   The tests land as their own commit on the slice branch, which is the reference point for the integrity review.
   Red tests never merge skipped.
   For phase-one slices without an ATDD step, the existing suites named in the slice are the behavior baseline and must pass before and after.
3. **Implementation step.**
   An implementation subagent implements the slice until the acceptance tests and all gates pass: `mise run check`, the slice's narrow tests, and `mise run test-integration` or the Pi and Microsandbox gates where the slice says so.
   It must not edit the ATDD tests; if it believes a test is wrong, it stops and reports the reason instead of changing it.
4. **Review step: two independent subagents in parallel.**
   - **Integrity review:** looks for test gaming, test tampering (the diff of test files since the ATDD commit), weakened assertions, skipped or deleted tests, special-casing of test inputs, overfitting to fixtures, mocks replacing the code under test, and disabled or bypassed gates.
   - **Correctness review:** reasons from the plan and decisions, not from the tests: does the change implement the specified behavior, preserve safety invariants (fences, authority, idempotency, atomicity, actor policy), and avoid scope creep or compatibility-only code?
     It checks the slice against every clause of section 3 that the slice's decisions cite, not against the summary in section 2.
     A slice that narrows or drops an approved clause needs a decision record and Mariusz's consent; a test or slice decision alone never narrows one.

   Each review reports findings with severity (important or nit) and a concrete failure scenario.
5. **Fix loop.**
   Any important finding goes back to the implementation subagent in the same slice and worktree.
   After fixes, both reviews run again on the full slice diff.
   The loop repeats until neither review has important findings; nits are listed in the PR.
   If important findings remain after three fix rounds, work stops and Mariusz decides.
6. **PR and merge.**
   Commits carry no agent co-author lines.
   The PR targets main in phase one or the integration branch in phase two, and states the slice goal, acceptance evidence, and review summary.
   After CI passes, the PR is squash-merged, and the slice branch and worktree are deleted.
   Nothing is force-pushed; conflicts are resolved by merging the target branch into the slice branch.
7. **Gate between slices.**
   The next dependent slice starts from the merged target branch, never from an unmerged slice branch.

Work stops for Mariusz's decision when a settled decision (Q1-Q28) or an accepted ADR proves infeasible, or when a slice cannot pass without weakening a test, a gate, or a safety invariant.

## 8. Testing

- The configurable coordinator runs fully in memory with its own repositories; it does not reproduce the legacy Store API (Q23).
- One repository conformance suite per coordinator repository runs against the memory and PostgreSQL implementations (Q23).
- The phase-one platform conformance suites keep running, now on PostgreSQL with a non-Workflow owner.
- The portable scenarios are: activation to PR, CI wait and repair limit, review approve, changes-requested loop and limit, stale review on push, clarification round trip, Human Handoff and resume, redirect reactivation, closure mid-activity, duplicate delivery, and unauthorized actor ignored (Q23).
- The legacy-equivalent template must pass every scenario that the legacy coordinator passes, compared with the golden transcripts and the reviewed divergence map (Q23).
- New-only behaviors run only against the configurable coordinator.
- Final gates for the M5 PR are the phase-one gate list, including `mise run test-integration`, the `test-pi-*` tasks, and the Microsandbox gates on the KVM qualification host.

## 9. Decision records to write

Record decisions with the repository decision-record procedure as the slices that implement them land.

- Supersede ADR 0007 for code-defined Definitions without a snapshot.
- Supersede the singleton Profile selector in ADR 0011.
- Supersede the Stage Assignment and Assignment Generation parts of ADR 0008.
- Record repository-owned Definitions, `omnigrex_event` signaling, outcome kinds and their evidence contracts, adapter state projection, and the clean-baseline cutover.
- Keep ADR 0001 (PostgreSQL execution ledger with GitHub as the collaboration interface) and ADR 0003.
- Note self-authored GitHub triggers as a deferred option.
- Each slice from V8 on updates the records written in F2 whose decisions it completes; F2d supersedes decision 0004 for `request_review` and `get_handoff`.
- Update `CONTEXT.md` at M5, not before: Workflow Definition, Stage, and the new terms Stage activation, Outcome, and `omnigrex_event`.

## 10. Out of scope

- Parallel Stages and joins.
- Non-GitHub integrations.
- Pull-Request-rooted Work Items.
- Issue description updates.
- Assignee triggers or actions.
- Outbound webhooks.
- Deployment-level budget ceilings.
- Self-authored GitHub triggers.
- The Planner, until M6.
- Configurable eligibility triggers, such as a UI or REST call that binds a Work Item (Q9).
- Conditional actions, such as an action that runs only while a label is present; the idea needed them only for the Planner's answer routing (decided 2026-12-10).
- `/omnigrex` commands in a review body that select a Stage; a human review is matched by its state (decided 2026-12-10).
- One event starting several Stages one after another; chained events express the same order (decided 2026-12-10).

## 11. Phase-two debt inherited from phase one

Phase one records this debt explicitly; phase two resolves it in the slices named.

- Workflow-keyed platform tables, foreign keys, active-Turn and successor indexes, and owner-specific admission (F1).
- Legacy purpose and outcome enumerations and hardcoded SQL budget limits (F1, with budgets replaced in V3 and V4).
- Legacy coordinator policy retained inside Store methods and presentation code (F1, with presentation replaced in V2).
- The legacy PostgreSQL result consumer and its business finalization transaction (F1, replaced in V1).
- Generic Work Item and resource persistence and actual non-GitHub production owner support (F1 for provider-neutral tables; non-GitHub owners stay out of scope).
- A structured generic agent outcome-reporting capability and trusted evidence requirements (V1 and V2).
- GitHub capability providers still bound to legacy publication, Change Proposal, and read-target state (V1).
- The reusable clarification group still bound to Workflow-keyed collaboration persistence and legacy pending-human-input guards (F1 and V6).
