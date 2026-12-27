# Design record: native Work Items and the Omnigrex UI

This is the approved record of the design review that Mariusz held from 2026-12-21 to 2026-12-23.
Both the [M8 plan](m8-native-work-items.md) and the [M9 plan](m9-omnigrex-ui.md) take their requirements from it, and neither narrows a clause of it.
Plans, slices, tests, and reviews cite it as "(UI-Q12)".
"Answer" quotes Mariusz verbatim; "Clause" states what the answer settles.
An answer of "yes" accepts the recommendation that the question carried, which the clause restates.
The last section holds points that writing the plans raised.

## Goals stated before the numbered questions

- "I'd like to prepare a UI for Omnigrex that would allow me to work with Omnigrex completely independently of GitHub. I want working with GitHub to be still possible and switching between working with Github and with Omnigrex UI should be supported."
- "I'm still fine with using GitHub as Git provider."
- "I don't want to build another layer on top of Github."
- "Make sure it is not GitHub specific on the Omnigrex core or UI side. Don't feel constrained by any backward compatibility."
- "Let's say we desigining omnigrex-like system from scratch and the Omnigrex UI will be the main place to manage the work items and handle running workflows. [...] In that omnigrex-like system, Github would be just addition to the omnigrex and operator can decide that it the system will work with GitHub for colaboration surface and is totally optional."
- "GitHub UI doesn't seem like a good interface for this kind of work. I think we can do much better in Omnigrex if we focus on the Agent-human interactions and how to make this productive."
- "if something in workflow is now possible by the human action on GitHub, this should be possible by human action on Omnigrex UI and it should be implicit (where possible)."
- "Whenever we have questions like this we should choose simplicity. Continuation of the work is important, but handling all the edge-cases in the super user friendly way is not something we work on here if that makes the code more complex."

Priorities: the overview of running Work Items, the inbox, Planner question rounds, and Human Handoff triage are required.
The Change Proposal's link and CI state, starting Work Items, and the cost overview are important.
Cancelling a running activation and the milestone tree are nice to have.
Plan comparison and approval, a diff viewer, and triage of review findings are out.

## Work Items and conversation

### UI-Q1 Fresh baseline

Answer: "yes"

Clause: One new clean baseline migration holds the native model, and every installation starts from an empty database.

### UI-Q2 Work Item reference

Answer: "yes to (a)"

Clause: A Work Item is referred to as `W-<n>`, from one sequence per installation, unique across repositories and never reused; its UUID stays internal.

### UI-Q3 One repository per Work Item

Answer: "yes"

Clause: Every Work Item belongs to exactly one code-host repository, chosen at creation and never changed.

### UI-Q4 Repositories

Answer: "yes"

Clause: Omnigrex discovers its repositories from the installation of the Developer App; there is no separate configuration.

### UI-Q5 Title and description

Answer: "yes"

Clause: Title and description are editable from either surface; every edit is a revision with its author; the last write wins; agents see the current text, and the next Turn is told that the description changed since the last one.

### UI-Q6 Changes to conversation entries

Answer: "yes, whatever makes the implementation simpler"

Clause: The conversation is append-only and entries written in the UI cannot be edited or deleted; an edited or deleted GitHub comment updates its entry, which is marked edited or deleted, and agents see the current text.

### UI-Q7 What the conversation holds

Answer: "B as recommended"

Clause: The conversation holds communication only: human messages, answers, amendments, steering, records of human actions, agent messages, question rounds, outcome summaries, Stage outputs and plan revisions, Human Handoff notices, and refusals.
Stage and Attempt state changes stay in the core tables only, and the UI merges both by time.
Stage outputs and plans are referenced, not copied.

### UI-Q8 Agent tools

Answer: "yes"

Clause: `get_work_item`, `list_conversation`, and `post_message` replace `get_issue`, `list_issue_comments`, and `comment_on_issue`, and the input source `issue` becomes `work_item`; agents never read an Issue directly, even a linked one.

### UI-Q9 Structured questions

Answer: "Yes. That would allow choosing the answer easier in the UI, because we will be able to render those as buttons or something, right?"

Clause: A clarification round holds one or more questions, each with optional options and an optional recommended option; the UI answers each question separately with buttons or free text; GitHub renders the round as Markdown and keeps one free-text `/omnigrex answer R3` for the whole round, which the agent interprets.

## Human actions

### UI-Q10 Built-in actions

Answer: "yes"

Clause: Every Work Item offers these without any Definition: start with a Workflow, comment, answer, amend, steer, resume, close, reopen, and edit title and description; cancelling a running activation comes later.

### UI-Q11 `omnigrex_action`

Answer: "yes"

Clause: A Stage declares `omnigrex_action: <name>` with a required `description`, an optional `input: none | optional | required` that defaults to `optional`, and `reactivates` as today; the button's label is the name; `/omnigrex <name>` works on GitHub without further declaration; `github_command` is removed; `github_label` stays as a GitHub-only trigger that a Stage may declare beside the action.

### UI-Q12 Edge cases of human actions

Answer: "yes, but could we treat a PR review as a message and inline comments to the code like an additional messages with line numbers? That way we could also keep this part provider agnostic. In the end we have a branch with the code on it and these messages. Then nothing stops the user to give the same information in the UI, it is just usually easier in Github PR directly. Would that work?"

Clause: Human pushes stay on the code host.
A button is enabled only while the core would admit its action; a declared action that is not admissible now shows disabled with the reason.
The UI ignores GitHub repository roles, deliberately.
Every click is idempotent, and a duplicate shows who already acted.
Reviews are settled by UI-Q25 and UI-Q26.

## GitHub collaboration integration

### UI-Q13 Enable switch

Answer: "yes"

Clause: One deployment-level setting turns the integration on or off for every repository of the installation.

### UI-Q14 Definitions with GitHub collaboration kinds

Answer: "yes"

Clause: A Definition that uses labels, comments, or label indicators is valid in every case; its actions and indicators apply only to a Work Item with a Linked Issue and are otherwise skipped and logged; its triggers fire only from the Linked Issue; with the integration off, doctor reports without failing that these kinds have no effect.

### UI-Q15 Linking

Answer: "work item should have at most one linked issue, but the same linked issue can be linked by multiple work items. I can think of multiple workflows that are running on the same github issue at the same time. Would that cause some issues? I can reconsider."

Clause: A Work Item has at most one Linked Issue; from the UI a human creates a new Issue or links an existing one that belongs to no Work Item; there is no unlinking.
How many Work Items an Issue may have is settled by UI-Q27.

### UI-Q16 Backfill at linking

Answer: "yes"

Clause: Intake of an Issue ingests its existing comments.
Linking an existing Issue ingests its comments and rewrites its body to the Work Item's description, keeping the original body quoted at the bottom in a collapsed section.
Creating an Issue writes the description and a link to the Work Item, without replaying the conversation.
New entries are then mirrored both ways.

### UI-Q17 Mirrored entries

Answer: "yes"

Clause: The Developer App posts a UI entry to the Linked Issue as "**<name>** in Omnigrex:" with the text and a link to the Work Item; a GitHub comment shows in the UI under its GitHub login.

### UI-Q18 Identity mapping

Answer: "yes"

Clause: Omnigrex users are not mapped to GitHub logins; "involving me" counts UI activity and the Work Items a user created.

## UI

### UI-Q19 Identity from the proxy

Answer: "yes. Single-user mode only if it doesn't add a lot to implementation or complexity."

Clause: The header names are configurable and default to `Remote-User`, `Remote-Name`, and `Remote-Email`; a request without the user header is refused; a person record is created at first sight; an explicit single-user mode uses a fixed name for local use, as long as it stays one setting.

### UI-Q20 Listener

Answer: "yes"

Clause: The UI has its own listener, `OMNIGREX_UI_ADDR`, which is off by default; the operator guide says to expose it only through the authentication proxy.

### UI-Q21 Backend and frontend

Answer: "I want REST API in Go backend and some TS framework for the UI."

Clause: The Go backend serves a REST API, and a TypeScript single-page application uses it (UI-Q35, Q36).

### UI-Q22 Inbox

Answer: "yes. What's \"idle attempt\"?"

Clause: The inbox shows Work Items that wait for input, are in Human Handoff, have an Idle Attempt, or are COMPLETED with an open Change Proposal; the "involving me" filter shows those the user created or acted on.
An Idle Attempt was then explained as active with nothing running or queued, such as a finished design that waits for `dispatch`.
[Decision 0119](../decisions/0119-show-what-needs-a-person-on-home.md) amended this and UI-Q23 on 2026-12-27: one page shows both lists.

### UI-Q23 Overview

Answer: "something like this. We can start with that and adjust."

Clause: The overview shows active Work Items of all repositories by default, with filters for repository, Workflow, and state; each row shows the active Stage, live agent metadata, the Change Proposal's link and CI state, elapsed time, and cost.

### UI-Q24 Terms

Answer: "yes"

Clause: `CONTEXT.md` gains Code Host, Linked Issue, Human Action, and Inbox, and a Work Item becomes a unit of software-development work owned by Omnigrex and optionally mirrored on a Linked Issue.

## Reviews, lifecycle, and mirroring

### UI-Q25 Reviews owned by Omnigrex

Answer: "yes"

Clause: A Review is a conversation entry with a verdict, the commit it judged, text, and inline comments with file, line range, and side; it comes from the Reviewer agent, a human on the pull request, or the UI.
Omnigrex's own record is the evidence of `review_approved`.
The Reviewer's review is still posted on the pull request as a native review.
A neutral trigger `review: approved | changes_requested` replaces `github_pull_request_review`.

### UI-Q26 Human reviews in the UI

Answer: "yes"

Clause: The UI offers a form with a verdict, text, and optional comments on a file and line, without a diff viewer; Omnigrex posts the Review on the pull request as a comment under the person's name, which never counts as a native GitHub approval.

### UI-Q27 Issues and Work Items are one to one

Answer: "yes"

Clause: An Issue belongs to at most one Work Item; Workflows that run in parallel are separate Work Items, of which one is linked to the Issue.

### UI-Q28 Workflows one after another

Answer: "yes"

Clause: A human may start another Workflow on a Work Item whenever no Attempt is active; its conversation and plans carry over.

### UI-Q29 Work Items without a Workflow

Answer: "yes"

Clause: A Work Item may exist without a started Workflow; it shows as "not started" under its own overview filter and never in the inbox; the planning Workflow's result is such a Work Item.

### UI-Q30 Closing after a merge

Answer: "that should be probably configurable in the workflow definition, but we can do that by default."

Clause: Omnigrex closes a Work Item when its Change Proposal is merged, after the merge outcome's actions ran; this is the default, and a Workflow Definition can turn it off.

### UI-Q31 Work Items that a Dispatcher starts

Answer: "yes"

Clause: `create_work_item` creates a native Work Item, and a sub-issue only when the source has a Linked Issue.

### UI-Q32 Names

Answer: "yes"

Clause: Branches are `omnigrex/w-123` and `omnigrex/publish/w-123/<stage>`, and the placeholders are `{work_item}` and `{source_work_item}`.

### UI-Q33 What reaches the Linked Issue

Answer: "yes"

Clause: Human messages and actions, agent messages, question rounds, Reviews without a pull request to hold them, and Human Handoff notices are always mirrored; outcome summaries and plans appear on the Issue only through a `github_comment` action; Omnigrex always shows everything.

### UI-Q34 Cost

Answer: "yes"

Clause: The runner reports tokens and Pi's cost estimate for each model call; Omnigrex stores them per Turn and sums them per Stage, Work Item, and repository; the UI labels the figure an estimate, which with a ChatGPT subscription is a list price and not what is paid.

### UI-Q35 Framework

Answer: "React"

Clause: The UI is React with TypeScript and Vite, and its build output is embedded in the Go binary.

### UI-Q36 REST API

Answer: "yes"

Clause: An OpenAPI document is the contract, the TypeScript client is generated from it, and live updates use server-sent events; the API uses the UI's proxy identity and is documented as unstable at first.

## Simplicity and delivery

### UI-Q37 Neutral Work Item actions

Answer: "yes"

Clause: The core actions `work_item_create` and `work_item_description_update` replace `github_issue_create` and `github_issue_description_update`; a Linked Issue follows through mirroring.

### UI-Q38 Who may start a Workflow

Answer: "yes"

Clause: `started_by: human` replaces `github_label` there and covers both the UI and the binding label.

### UI-Q39 Answering a round

Answer: "yes"

Clause: The UI sends one submission per round after the person went through its questions, and asks for confirmation when some are unanswered.

### UI-Q40 Resuming with a note

Answer: "yes"

Clause: Resuming from a Human Handoff accepts an optional note that the agent gets in its next Turn.

### UI-Q41 When GitHub is unavailable

Answer: "yes"

Clause: A UI action succeeds in Omnigrex first; mirroring is retried in the background, and a lasting failure shows on the Work Item but never stops the work.

Amendment (2026-12-23): "yes, show an error while GitHub is down"
Starting or resuming work, and an action that needs the pull request, reads GitHub; while GitHub cannot be read, it shows an error, changes nothing, and can be repeated.

### UI-Q42 Turning the integration off

Answer: "yes, simplicity first. I don't want to build an app prepared for everything when I still don't know it is useful. Whenever we have questions like this we should choose simplicity. Continuation of the work is important, but handling all the edge-cases in the super user friendly way is not something we work on here if that makes the code more complex."

Clause: Linked Issues stop syncing and their Work Items carry on; after the integration is turned on again, new activity syncs and missed activity is not caught up.
Where a later question has a simple answer that lets work continue and a friendlier one that is more complex, the simple one is chosen.

### UI-Q43 Public repositories

Answer: "yes"

Clause: Mirrored entries show only the person's display name, never an email address or login; the link to the Work Item appears only when the operator sets the UI's address.

### UI-Q44 Attachments

Answer: "yes"

Clause: UI messages are Markdown text without uploads; an entry from GitHub links to its original comment.

### UI-Q45 Phones

Answer: "yes"

Clause: The inbox, answering, and resuming work well on a phone; the other pages are designed for a desktop first.

### UI-Q46 History

Answer: "yes"

Clause: Work Items and conversations are kept forever, without delete or archive; Agent Sessions keep their retention policy.

### UI-Q47 Two milestones

Answer: "yes"

Clause: M8 delivers the native foundation with the fresh database while GitHub stays the way to use Omnigrex; M9 delivers the REST API, the UI, and usage and cost, without another database reset; each is qualified on its own.
UI-Q49 amended this on 2026-12-23: M8 need not be usable by itself.

### UI-Q48 Documents

Answer: "yes, you can update this worktree with the latest changes from main if that helps."

Clause: The two plans carry this record, slices, and the decision records they change; viewing agent sessions becomes a separate Issue, drafted for approval.

### Settled outside the numbered questions: agent session content

Answer: "I'm ok with it being a separate issue. Keep the security simple there. Ideally, I don't want to keep everything in DB, sessions are already stored with retention policy, and maybe reading those directly would be a simple solution there."

Clause: Showing what an agent said and ran is not part of M8 or M9.

## Points raised while writing the plans

Mariusz answered these on 2026-12-23.

### UI-Q49 Default of the integration setting

Answer: "it can, be, but don't worry about omnigrex being usable in the meantime. I can keep using the current version until M9. Everything in the meantime can be unusable if that makes implementation easier."

Clause: The GitHub collaboration integration is on by default.
Versions between the current one and M9 may be unusable, and nothing is built only to keep them usable.
This amends UI-Q47: GitHub does not have to stay a working way to use Omnigrex during M8.

### UI-Q50 `Closes #N` when closing after a merge is off

Answer: "yes"

Clause: A pull request carries `Closes #N` only when the Work Item has a Linked Issue and its Workflow closes after a merge; otherwise GitHub would close the Issue, and mirroring would close the Work Item that UI-Q30 lets the Workflow keep open.

### UI-Q51 An Issue for a planned Work Item

Answer: "it can, but same as for Q49 - simplicity is the key"

Clause: `work_item_create` follows the rule of UI-Q31 and creates an Issue when the source has a Linked Issue, as long as both share one implementation.

### UI-Q52 Pull request activity with the integration off

Answer: "yes"

Clause: Reviews and pushes on the pull request still count, because they belong to the Code Host; `/omnigrex` commands and labels on it do nothing.

### UI-Q53 Reviews dismissed on GitHub

Answer: "yes"

Clause: Dismissing a review on GitHub does not change Omnigrex's record; GitHub's own branch protection still applies when the pull request is merged.

### UI-Q54 Integration branch

Answer: "yes"

Clause: Slices merge into an integration branch, which reaches `main` once after qualification, because the Workflow files on `main` also run this repository's own Workflows, and one file with a kind that the deployed version does not know makes all of them unusable.
The question proposed this for M8 only; because Mariusz keeps using the current version until M9 (UI-Q49), the branch carries both milestones.

### UI-Q55 New work after a merge

Answer: "yes"

Clause: A Work Item whose Change Proposal was merged starts no further Workflow, as today, also when `close_on_merge` is off; more work needs a new Work Item.
This narrows UI-Q28 for merged work, because a Work Item has one Change Proposal.
