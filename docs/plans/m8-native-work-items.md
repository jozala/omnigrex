# Milestone M8: native Work Items

## Document status

**Status: delivered on the integration branch `native-work-items` and qualified there at 058c9a0b on 2026-12-24; merged to `main` together with M9 in #363 on 2026-12-27 (UI-Q54).**
Implementation was authorized on 2026-12-23.
The slices were merged as S1 (#332), S2 (#334), S3 (#338), S4 (#337), S5 (#340), S6 (#341), S7 (#342), S8 (#339), S9 (#343), and S10 (#344).
CI passed on every slice pull request, and the last one had the same tree as 058c9a0b.
On a Linux/amd64 host with KVM, `mise run check`, `mise run test-integration`, `mise run test-microsandbox`, and `mise run test-pi-upgrade` in bundle mode passed at 058c9a0b.
On macOS, the Pi integration, workflow, recovery, and bundle requalification gates and `mise run test-compose` passed at 058c9a0b with Docker.
No live provider was used, and nobody has run the [upgrade](../operators/upgrades.md#upgrade-to-the-release-that-brings-the-ui) on a real installation yet.
Delivery amended the record once: starting and resuming show an error while GitHub cannot be reached (UI-Q41).
The amendments of decisions 0106 to 0110 and of the earlier decisions that they change record the choices made during the slices.
Mariusz settled the design from 2026-12-21 to 2026-12-23 in the [design record](native-work-items-and-ui-design-record.md), which M8 shares with [M9, the Omnigrex UI](m9-omnigrex-ui.md); this document cites it as "(UI-Q12)".
The record states every approved clause, and this plan never narrows one.
Releases and deployments are not authorized.
This file is the authoritative copy of the M8 plan.

## 1. Context and scope

A Work Item is a GitHub Issue today.
Its identity is derived from the Issue, its title, description, and comments are read live from GitHub for every prompt, its clarification rounds belong to one channel, and its branches carry the Issue number.
The coordinator core imports no GitHub package (decision 0087), but it cannot hold a Work Item that has no Issue.

M8 makes Omnigrex the owner of Work Items and their conversation, and turns GitHub Issues into an optional integration.
GitHub stays the Code Host: repositories, Workflow Definitions, branches, pull requests, checks, and merges.
M8 is a foundation and need not be usable by itself: people keep the current version until M9 is qualified, and nothing is built only to bridge that time (UI-Q49).

M8 delivers:

- Work Items with their own identity, revisions of title and description, and an optional Linked Issue.
- A stored conversation that agents read through neutral tools and prompts are built from.
- Mirroring between a Work Item and its Linked Issue.
- One model of Human Actions, with `omnigrex_action`.
- Reviews that Omnigrex owns.
- Work Items without a Workflow, several Workflows one after another, and closing after a merge.
- Clarification questions with options.
- A deployment setting that turns the GitHub collaboration integration off.

## 2. Design

### 2.1 Work Item

A new clean baseline replaces the current migrations, and every installation starts from an empty database (UI-Q1), as decision 0084 did before.

A Work Item has a random UUID, its reference `W-<n>` from one sequence, its repository, an optional Workflow, and its title and description as revisions with author and time (UI-Q2, Q3, Q5, Q29).
A repository row holds the Code Host's identity of the repository; intake creates it on first use, and M9 adds discovery (UI-Q4).
The Linked Issue is a separate row that is unique by Work Item and by Issue (UI-Q15, Q27); it replaces the opaque `subject` as the thing the GitHub integration resolves an event by.
The person who acted is stored with a kind (Omnigrex user, GitHub user, Omnigrex, agent, or bot), a name, and an external ID, and the two kinds of people are never mapped to each other (UI-Q18).

Branches are `omnigrex/w-<n>` and `omnigrex/publish/w-<n>/<stage>` (UI-Q32).
`{work_item}` and `{source_work_item}` render as `w-<n>` in paths and messages.
A pull request names its Work Item, and carries `Closes #N` as UI-Q50 proposes.

### 2.2 Conversation

An entry has a position, a kind, an author, its time, and either its own text or a reference to the record that holds it.
The kinds are those of UI-Q7.
Question rounds and answers reference the collaboration records, and outcomes, outputs, and plans reference their Stage activation, so each text exists once.
An entry from GitHub keeps the ID and URL of its comment, which makes ingestion idempotent and lets edits and deletions find it (UI-Q6, Q44).
Comments on the Change Proposal's pull request are entries as well, because the resume context reads them today.

Prompts take the `work_item` input and the resume context from the conversation instead of GitHub (UI-Q8).
The rules of decision 0094 stay: every entry is attributed with its author and kind, the newest whole entries fill the existing 16,000-character budget, and the prompt says how many it left out.
The next Turn after a description change is told that it changed (UI-Q5).

`get_work_item`, `list_conversation`, and `post_message` replace the three Issue tools in every Role Policy that had them, and the Roles' guidance and the Agent Profiles speak of the Work Item.
The tools for pull requests, checks, and CI keep their names, because they belong to the Code Host.
The number of MCP tools stays the same, which the series budget of decision 0103 requires.

### 2.3 Mirroring

Inbound, Omnigrex ingests comments on the Issue and the pull request with their edits and deletions, body and title edits, and closing and reopening.
Intake and linking an existing Issue ingest the comments that already exist (UI-Q16); a command in one of them does nothing.
Comments by Omnigrex's own Apps that mirror an entry are recognized by their marker and never ingested again.

Outbound, a mirroring job posts each entry of the kinds in UI-Q33 that did not come from the Issue, in conversation order, with the format of UI-Q17 and UI-Q43.
The job is separate from the ordered effect queue, so a failure never holds up a Workflow (UI-Q41); it retries with a limit and then records the failure on the Work Item.
Title and description are written as current text, so the last write wins.
What Omnigrex adds to an Issue body, such as the link to a Source Work Item, sits in a marked block at the end that ingestion ignores.
Closing either side closes the other.
Labels that `work_item_create` or `create_work_item` names apply only to an Issue that mirrors the new Work Item.

Labels stay a level-based presentation of the core state (decision 0083).

### 2.4 Human Actions

The core offers one operation per built-in action (UI-Q10) and one for a declared action.
Each takes the acting person and an idempotency key, and a repeated key returns the first result with the person who acted (UI-Q12).
The key of an action that moves the Workflow is made from the Work Item, the action, and the latest Attempt and activation that the person saw, so two people who click the same button act once.
Messages and answers carry a key of their own per submission.
GitHub events call the same operations that the M9 API will call.

`omnigrex_action` is a core trigger kind with the fields of UI-Q11.
The integration maps `/omnigrex <name>` to it, on the Linked Issue and on the pull request.
`github_command` is removed, and `github_label` stays.
The feedback on an unknown command lists the declared actions with their descriptions.

A query returns the actions of a Work Item with whether each is admissible now and, if not, why; it uses the same admission rules as the trigger itself, so the two cannot disagree.

Resume accepts a note (UI-Q40), which the resume context delivers.
On GitHub, `omnigrex:run` stays the resume action, and a comment remains the way to add a note.
GitHub triggers keep checking repository roles; the core operation does not, which leaves the decision to its caller (UI-Q12).

### 2.5 Reviews

A Review is a conversation entry with the fields of UI-Q25.

- `submit_review` keeps posting the native review with the Reviewer App and its recovery, and records the Review once that settled.
- Every other review submitted on the pull request is ingested with its inline comments, whatever its state or author, because agents read them all today; only a person's verdict fires the trigger.
- Dismissing a review on GitHub changes nothing here (UI-Q53).
- The core operation for a Review from the UI records it and posts it on the pull request as a comment (UI-Q26); M9 adds the form.

`review_approved` and `review_changes_requested` verify the recorded Review of the declaring activation on the current head, so the review watermark that compares GitHub review IDs is no longer needed.
The `review` trigger replaces `github_pull_request_review` and fires for people's Reviews only, wherever they came from.
`list_pull_request_reviews` is renamed to `list_reviews` and reads Omnigrex's record; `list_review_threads` keeps reading the replies on GitHub.

### 2.6 Lifecycle

A Work Item without a Workflow is "not started" (UI-Q29).
Starting a Workflow is admitted when no Attempt is active: before the first one, after COMPLETED, in Human Handoff, and on a dormant Work Item (UI-Q28).
An Idle Attempt is active, so a person closes and reopens the Work Item to leave it.
A new Workflow has its own Participants (decision 0082), while the conversation, the plans, and an open Change Proposal carry over.
As today, a Work Item whose Change Proposal was merged starts nothing new, and more work needs a new Work Item (UI-Q55).

On GitHub, adding another binding label starts the other Workflow under the same rule, and Omnigrex removes the earlier label.
`started_by: human` admits the label and, in M9, the UI (UI-Q38).

`close_on_merge` is a top-level member of a Workflow Definition, `true` by default (UI-Q30).
When the Change Proposal is merged, by a merge Stage or by a person, which Omnigrex learns from the pull request's `closed` event, it closes the Work Item after the merge outcome was recorded and its actions ran.
The rest of closing follows today's rules: an Attempt that is still active is cancelled.

### 2.7 Work Items that Workflows create

`work_item_create` creates a Work Item without a Workflow, and `work_item_description_update` writes a new description revision (UI-Q37).
`create_work_item` creates and starts a native Work Item without calling GitHub, so its creation, relation, and pins are one transaction (UI-Q31).
An Issue for either, and its nesting as a sub-issue, is created by the mirroring job when the source has a Linked Issue (UI-Q31, Q51).
`list_work_items`, `depends_on`, plans, and events to the source name Work Items by `W-<n>`.

### 2.8 Definition kinds and the integration setting

| Group | Kinds |
| --- | --- |
| Core | `omnigrex_event`, `omnigrex_action`, `review`, `work_item_create`, `work_item_description_update` |
| Code Host | `github_push`, `github_checks`, `github_merge`, `repository_publish` |
| GitHub collaboration | `github_label` as trigger and indicator, `github_comment`, `github_label_add`, `github_label_remove` |

A Definition may use every group whatever the setting is; collaboration kinds are skipped and logged for a Work Item without a Linked Issue (UI-Q14).
`OMNIGREX_GITHUB_COLLABORATION` turns the integration on or off (UI-Q13).
Off means that Issue events, `/omnigrex` commands, and labels are ignored and nothing is mirrored, while pushes, pull requests, reviews, and checks still count (UI-Q42, Q52).

### 2.9 Structured questions

A question of `request_clarification` gains optional `options`, each with an ID and a label, and an optional `recommended` option ID (UI-Q9).
The answer record can hold a chosen option and free text per question, or one free text for the whole round.
GitHub renders options as a list with the recommendation marked, and answers stay free text there.

## 3. Facts the design relies on

- The Work Item ID is a UUIDv5 of the Issue (`internal/provider/github/subject.go`), and `coordinator_work_items` has no title or description.
- `work_item_collaboration` admits one channel per Work Item, and `AdmitHumanInput` already takes its source as data (`internal/collaboration`).
- `request_clarification` already takes several questions with IDs.
- `omnigrex/issue-` is used in about six places outside tests in `internal/provider/github`.
- Opening a pull request always adds `Closes #N` (`internal/github/api.go`).
- `create_work_item` reserves its key, creates the Issue, and binds it in separate steps, which its recovery reconciles (`internal/coordinator/started.go`).
- Plan revisions and pins are complete in PostgreSQL.
- The Reviewer's evidence is read from GitHub and bounded by a review watermark (`internal/provider/github/reads.go`).
- `pull_request.closed` is ignored today (`internal/github/webhook/normalize.go`), although the Developer App receives it.
- One invalid Workflow Definition makes every Definition of the repository unusable (`internal/coordinator/definition/loader.go`), and this repository runs the Workflow files it ships.
- The 25 MCP tools use the whole series budget, so a further tool needs a new budget (decision 0103).

## 4. Delivery

### 4.1 Slices

| Slice | Capability | Clauses | Depends on | Acceptance scenarios | Size |
| --- | --- | --- | --- | --- | --- |
| S1 Work Items of their own | New baseline, `W-<n>`, repository, title and description, Linked Issue, person kinds, branch names, placeholders, pull request text | UI-Q1, Q2, Q3, Q5, Q15, Q18, Q24, Q27, Q32 | none | `issue-becomes-native-work-item`, `issue-belongs-to-one-work-item`, `branch-carries-work-item-reference`, `publish-path-carries-work-item-reference` | L |
| S2 Stored conversation | Entries, intake backfill, comment edits and deletions, inbound title and body edits, prompts and resume context, the three neutral tools, the `work_item` input | UI-Q5, Q6, Q7, Q8, Q16, Q44, Q46 | S1 | `intake-ingests-existing-comments`, `edited-comment-reaches-next-turn`, `deleted-comment-leaves-the-prompt`, `turn-learns-description-changed`, `pull-request-comment-reaches-resumed-turn`, `plan-entry-references-its-output`, `backfilled-command-does-nothing` | L |
| S3 Mirroring | The outbound job, outbound title and description, closing in both directions, creating and linking an Issue as core operations, visible failure | UI-Q5, Q15, Q16, Q17, Q33, Q41, Q43 | S2 | `entry-appears-on-linked-issue-once`, `outcome-summary-stays-off-the-issue`, `description-edit-syncs-both-ways`, `closing-either-side-closes-both`, `github-outage-does-not-stop-work`, `link-existing-issue-keeps-its-body`, `create-issue-does-not-replay` | L |
| S4 Human Actions | Core operations with idempotency, `omnigrex_action`, admissible actions, resume with a note, command feedback | UI-Q10, Q11, Q12, Q40 | S2 | `declared-action-starts-stage`, `command-runs-declared-action`, `inadmissible-action-names-reason`, `same-action-by-two-people-acts-once`, `resume-note-reaches-agent` | M |
| S5 Reviews | Recorded Reviews, evidence, the `review` trigger, `list_reviews`, Reviews from the core operation | UI-Q12, Q25, Q26, Q53 | S2 | `recorded-review-is-approval-evidence`, `review-of-old-head-is-no-evidence`, `comment-only-review-is-listed`, `human-pull-request-review-starts-stage`, `core-review-posts-comment-not-approval` | L |
| S6 Lifecycle | Work Items without a Workflow, one Workflow after another, `started_by: human`, `close_on_merge` | UI-Q28, Q29, Q30, Q38, Q50, Q55 | S3, S4 | `not-started-work-item-waits-for-human`, `development-follows-planning-on-one-work-item`, `active-attempt-refuses-other-workflow`, `merge-closes-work-item`, `close-on-merge-off-keeps-work-item-open` | M |
| S7 Work Items that Workflows create | The two core actions, native `create_work_item`, optional Issues, names in lists, plans, and events | UI-Q29, Q31, Q37, Q51 | S6 | `planning-creates-unstarted-work-item`, `planned-development-implements-published-plan`, `dispatcher-starts-work-item-without-issue`, `linked-source-gets-sub-issue`, `retry-creates-one-work-item` | L |
| S8 Structured questions | Options and recommendation, answers per question, Markdown on GitHub | UI-Q9 | S2 | `round-renders-options-and-recommendation`, `option-answer-reaches-agent`, `free-text-answers-whole-round` | S |
| S9 Integration setting | The setting, skipped kinds, doctor's report | UI-Q13, Q14, Q42, Q49, Q52 | S5, S7 | `integration-off-runs-development-to-merge`, `collaboration-kinds-skipped-without-issue`, `integration-back-on-syncs-new-activity`, `doctor-reports-kinds-without-effect` | M |
| S10 Templates, guides, and qualification | The five shipped Workflows and their Profiles on the new kinds, all guides, the glossary, an end-to-end run | UI-Q24, Q47, all | S8, S9 | `milestone-delivers-on-native-work-items` | L |

The acceptance harness is the scenario suite in `internal/scenario`, with the fake GitHub and scripted agents, and PostgreSQL where storage changes.
Scenarios without an Issue call the core's Human Action operations directly, as the M9 API will.
A slice may leave Omnigrex unusable as a product (UI-Q49), but its own tests and CI pass; it changes a shipped template only where a test needs it, and S10 migrates them all.

S1 and S2 run alone, because they change what everything else stands on.
S3, S4, S5, and S8 can then run in parallel; S6, S7, S9, and S10 follow in order.
Hot spots are the prompt inputs in `internal/provider/github` (S2, S5), the Definition kinds (S4 to S7), and the Role Policies and tool fixtures (S2, S5, S8).
Baseline changes after S1 go into new migrations.

### 4.2 Delivery process

Every slice follows the slice delivery process: its own worktree and branch from the integration branch `native-work-items` (UI-Q54); ATDD tests written from this plan and the design record, red, and committed first; implementation that leaves those tests untouched; independent integrity and correctness reviews against the record; fix rounds until no important finding remains, with a stop after eight (authorized on 2026-12-23); and a draft PR merged after CI passes, with or without per-PR approval as Mariusz authorizes.
`mise run check` and the narrowest tests run for every slice, and `mise run test-integration` for slices that change PostgreSQL or Docker-backed behavior.

The integration branch carries M8 and M9, takes in `main` often, and reaches `main` through one pull request after M9 is qualified (UI-Q54).
M8 is qualified on that branch by its gates and scenarios, without a deployment.
The upgrade then happens in one step: deploy the new version with an empty database, and merge the integration branch with the Workflow files that need it.
The upgrade guide also says to delete old `omnigrex/w-*` branches before a later fresh installation, because its sequence starts at 1 again.

## 5. Decision records

- [0106: Own Work Items in Omnigrex and mirror them on an optional Linked Issue](../decisions/0106-own-work-items-in-omnigrex.md): UI-Q1 to Q3, Q5, Q13 to Q18, Q27, Q31 to Q33, Q41 to Q43.
- [0107: Store the Work Item conversation and build prompts from it](../decisions/0107-store-the-work-item-conversation.md): UI-Q6 to Q8, Q46.
- [0108: Trigger Stages by hand through one `omnigrex_action`](../decisions/0108-trigger-stages-by-hand-through-omnigrex-action.md): UI-Q10 to Q12, Q38, Q40.
- [0109: Own Reviews in Omnigrex](../decisions/0109-own-reviews-in-omnigrex.md): UI-Q12, Q25, Q26.
- [0110: Run Workflows one after another on a Work Item and close it after a merge](../decisions/0110-run-workflows-one-after-another.md): UI-Q28 to Q30.

## 6. Out of scope

- The REST API, the UI, repository discovery, and usage and cost, which M9 delivers (UI-Q47).
- Migrating existing databases (UI-Q1).
- Another Code Host than GitHub, and Change Proposals without a pull request.
- Several Work Items on one Issue, and unlinking (UI-Q15, Q27).
- Switching the integration per repository (UI-Q13).
- Catching up on activity missed while the integration was off (UI-Q42).
- Cancelling a running activation (UI-Q10).
- Deleting or archiving Work Items (UI-Q46).
