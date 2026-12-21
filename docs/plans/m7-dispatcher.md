# Milestone M7: the Dispatcher and autonomous milestone delivery

## Document status

**Status: delivered on main through slices S1 to S10 (S1 in #310, S2 in #312, S3 in #313, S4 in #304, S5 in #307, S6 in #311, S7 in #314, S8 in #303, S9 in #315, S10 in #308) and qualified at 072e73d5 on 2026-12-22: CI passed on every slice pull request and on `main` at 072e73d5 (`check`, `docker-check`, `microsandbox`, `development-qualification`, and the deploy smoke gates); locally on macOS, `mise run check` passed apart from four packages that do not run on that host, `go test -race ./.github/workflows` and `mise run docs-site-check` passed, and `mise run test-integration` failed only on five Docker and filesystem-safety tests that fail on unmodified `main` there too, which CI runs on Linux.**
Mariusz settled the design in a design review from 2026-12-17 to 2026-12-20, including the audit points of section 4; this document cites those decisions as "(M7-Q12)".
Section 2 records every question with Mariusz's answer quoted verbatim and the clause it settles; section 3 turns the clauses into design and never narrows a clause of section 2.
Questions that were reshaped during the review stay in section 2 with a note naming the questions that settled them.
Section 4 summarizes the independent audits that followed the design review; Mariusz settled their open points as M7-Q66 to Q79.
Delivery amended the record twice, each with a dated line after its clause and a decision record: Mariusz renamed the Side Pull Request branch (M7-Q54, decision 0101), and the orchestrator added `state_since` and the Human Handoff's Stage to `list_work_items` during S9 (M7-Q28, decision 0097).
S9 verified the recommended bypass setup on a real repository on 2026-12-21 (section 3.10).
Decision 0103 came from delivery, and the amendments of decisions 0099 and 0101 record the further choices made in slices S5 and S7.
No release tag or production deployment is part of this plan.
It builds on the [phase-two plan](omnigrex-2.0-phase-2-configurable-coordinator.md) and the [M6 plan](omnigrex-2.0-m6-planner.md), whose decisions and terms it uses.
This file under `docs/plans/` is the authoritative copy of the M7 plan.

## 1. Context and scope

Omnigrex runs one Workflow per Work Item, and nothing connects two Work Items.
A Workflow's triggers fire only on its own Issue and Change Proposal, an `omnigrex_event` never leaves its Work Item, an agent's read tools see only its own Issue, and only a human binds a Work Item (decision 0093).
A Planner can create a Planned Issue, but that Issue starts nothing until a human binds it, and its link to the source lives only in GitHub text.
Nothing in Omnigrex merges a Pull Request.

So a milestone delivered in vertical slices, as in the slice-delivery process, needs a human relay today: a human binds every slice, merges every Pull Request, and tells the planning side what finished.
M7 removes the relay with generic primitives (M7-Q3), so that a milestone runs autonomously unless an agent decides it needs a human (M7-Q1), while the human keeps the lead (M7-Q7):

- The Dispatcher Role, which manages Work Items on the human's behalf (M7-Q18, Q19).
- Started Work Items: a Dispatcher creates and binds them with `create_work_item`, the started Workflow admits them through `started_by`, and the Dispatcher reads their state with `list_work_items` (M7-Q13, Q22, Q23, Q28).
- Events from a Started Work Item to its Source Work Item, `omnigrex_event` with `to: source` (M7-Q16, Q24).
- A `github_merge` Stage kind with a merge-conflict path back to the implementing Agent Session (M7-Q5, Q25 to Q27).
- Pinned plans and the `get_plan` tool, so every Started Work Item reads the plan chain it was started under (M7-Q34, Q42).
- A `repository_publish` Stage kind that writes a plan verbatim into a Side Pull Request (M7-Q43, Q54).
- `on_limit_exhausted` routing within a Work Item, and unknown-command feedback that lists the Workflow's trigger commands (M7-Q39, Q61).
- A `github_checks` Stage that waits for the checks of the default branch (M7-Q66).
- A built-in comment when a Source Work Item closes while its Started Work Items stay open (M7-Q72).
- Two templates, `milestone` and `slice`, their Agent Profiles, one page for every `/omnigrex` command, and five new domain terms (M7-Q10, Q59, Q65).

A Definition that uses none of these behaves as today (M7-Q23).

## 2. Approved design record

Every clause below was approved by Mariusz; slices, tests, and reviews take their requirements from this section.
"Answer" quotes Mariusz verbatim; "Clause" states what the answer settles.

### M7-Q1 Autonomy goal

Answer: "I want the process to be fully autonomous unless there is a problem that agents decide are hard enough to ask human about."

Clause: The milestone process runs without human steps except where an agent declares it needs a human.

### M7-Q2 Agents may start Work Items

Answer: "Agent may start Work Items. That's needed and I agree on that. We just need to find a good way to specify how and when they can do this."

Clause: Agents may start Work Items, under explicit rules for how and when.

### M7-Q3 Generic primitives, not orchestration-specific configuration

Answer: rejected a `work_items` Stage block as "specifically designed for work orchestration only"; "I'm looking for more generic approach." Then: "I like the proposed approach."

Clause: The design adds generic primitives: linked Work Items, a `create_work_item` tool granted to a new Role, `started_by` on the started Workflow, `omnigrex_event` with `to: source`, a `github_pull_request_merge` action, and a `list_work_items` read tool. Events wake an agent; the agent reads the actual state.

Amended by M7-Q25: merging is a `github_merge` Stage kind, not an action.

### M7-Q4 Stops are report-only

Answer: "start with report-only"

Clause: When a started Work Item stops, the starting agent is informed; it cannot resume or close it.

### M7-Q5 Merge conflicts

Answer: "agent should be given the opportunity to resolve the conflicts. It should be the same session that was working on implementation (can be a separate stage if that make it easier)."

Clause: A merge conflict goes to an agent to resolve, in the Agent Session that implemented the Change Proposal; a separate Stage is acceptable.

### M7-Q6 Idempotent creation

Answer: "yes"

Clause: `create_work_item` is idempotent, so a retried Turn does not create duplicate Issues.

### M7-Q7 The human is the lead

Answer: "it also cannot be lead because the motto of Omnigrex is 'Build a team of agents. Keep the lead.' so the human is the lead." Also not "orchestrator" nor "coordinator".

Clause: The new Role's name implies neither leadership nor the Omnigrex application.

### M7-Q8 Role name and responsibility

User: "I think the idea presented there says that the planner is for grilling and dispatcher just use tools to create the tasks. I think I like the idea, also because dispatcher can be a simpler model (than planner). The thing that I still not quite like about the name is that it's limiting. I need a role that would manage the issues. Create them, prioritize, put for further analysis or design, etc. Would dispatcher still work?"

Settled part: The Planner grills; a separate new Role uses tools to manage Work Items, and it may run a simpler model than the Planner. Its name must cover managing Issues broadly (create, prioritize, route for further analysis or design), not only dispatching.

Settled by M7-Q18 and M7-Q19.

### M7-Q9 Design approval is an explicit human command

Answer: "(b)"

Clause: The template's design Stage goes idle after the plan, and a human's `/omnigrex dispatch` comment on the milestone Issue starts the new Role's Stage; the comment's text reaches it as input. Everything after that runs autonomously. A Definition may still wire design to dispatch through an event (M6-Q2).

Refined by M7-Q55: `/omnigrex dispatch` first publishes the plan, then the Dispatcher starts.

### M7-Q10 Scope

Answer: "I agree, and I don't want a fresh session per activation at all for now, not even as a follow up."

Clause: M7 delivers the new Role, linked Work Items, `create_work_item`, `started_by`, `omnigrex_event` with `to: source`, `list_work_items`, Definition-driven merging with a merge-conflict path, the `milestone` and `slice` templates with their Agent Profiles, and repository-owner documentation. A fresh Agent Session per activation is not part of M7 and is not recorded as a follow-up.

### M7-Q11 Only the new Role creates Work Items

Answer: "Yes."

Clause: In M7 only the new Role holds `create_work_item`; granting it to other Roles is a later decision.

### M7-Q12 Same repository

Answer: "yes"

Clause: `create_work_item` creates the Issue in the source Work Item's repository only.

### M7-Q13 One call creates and binds

Answer: "yes"

Clause: One idempotent call creates the Issue and binds it to the named Workflow; unbound Issues remain the job of `github_issue_create`.

### M7-Q14 Tree of links, nesting allowed

Answer: "yes"

Clause: A Work Item has at most one source; nesting is allowed and governed only by `started_by` and its caps; `list_work_items` lists direct links.

### M7-Q15 No linking of existing Issues

Answer: "yes"

Clause: Links come only from `create_work_item`; human linking of existing Issues is out of M7.

### M7-Q16 Events go only to the source

Answer: "yes"

Clause: `to: source` is the only cross-Work-Item event target in M7.

### M7-Q17 Closing the source does not cascade

Answer: "yes"

Clause: Closing a source Work Item's Issue cancels only its own Attempt; started Work Items continue, and the cancel comment says they stay open.

The comment is built in: M7-Q72.

### M7-Q18 The Role is the Dispatcher

Answer: "Dispatcher"

Clause: The new Role is the Dispatcher (`DISPATCHER`). (Settles M7-Q8.)

### M7-Q19 Broad Role, M7 tools only

Answer: "yes"

Clause: The Dispatcher is the Role that manages Work Items on the human's behalf. In M7 its Role Policy holds `create_work_item`, `list_work_items`, the Issue read tools, `comment_on_issue`, the clarification tools, and `complete_stage`; no repository write, `open_pr`, or `submit_review`. Tools that act on existing Issues come in later milestones.

### M7-Q20 Priority is the order of starting

Answer: "Will it know that he can only call create_work_item for items that can start now and will it have the opportunity to start the second batch when issues will be implemented? If so, yes, because the order prepared in the design phase by the planner can be read from the plan."

Clause: In M7 priority is the order in which the Dispatcher starts Work Items. The Dispatcher starts only Work Items that can start now, reading the order and dependencies from the plan, and is woken again as started Work Items finish so it can start the next batch. An explicit priority field and execution-queue priority are later milestones.

Dependency recording: M7-Q40.

Limit on Work Items in flight: M7-Q70.

### M7-Q21 Dispatcher outcome kinds

Answer: "yes"

Clause: The Dispatcher may declare `done`, `needs_human_input`, and `blocked`; `plan_published` stays Planner-only.

### M7-Q22 `create_work_item` contract

Answer: "yes"

Clause: `create_work_item(key, workflow, title, body, labels?)`. `key` is unique within the source Work Item; the same key with the same content returns the existing Work Item, with different content it is refused. The body is rendered like a Stage output (mentions live only for the source Issue's human participants, `/omnigrex` lines escaped, never cut; too large is rejected). The new Issue carries a "Started from #N" line and a hidden marker, and the source Issue gets a linking comment. PostgreSQL records the link (source Work Item, key, Issue number, Workflow); `list_work_items` and `to: source` read it from there. Labels follow existing rules: never a binding label, `omnigrex:run`, or an indicator.

### M7-Q23 `started_by`

Answer: "yes"

Clause: A Definition's optional `started_by` lists `github_label` (human binding) and `workflow: <name>` entries with a required `max_per_source`. Absent means human binding only. Without `github_label`, a human binding label is rejected with the reason. `max_per_source` counts every Work Item one source created into this Workflow across all its Attempts; a call over it is refused with the reason. The shipped `slice` template allows both a human label and `workflow: milestone`.

### M7-Q24 Event delivery to the source

Answer: "'In Human Handoff, completed, or closed, the event is recorded and logged, and starts nothing.' completed can trigger the dispatcher again right? 'Events within the same Work Item stay forbidden there.' why?, the remaining part sounds good."

Settled part: An event with `to: source` reaches the source's latest Attempt. While it is active (running, idle, or waiting), the event queues like any `omnigrex_event`, with supersession and the Stage's budget. The subscribing Stage comes from the source's current Definition snapshot by event name; an unsubscribed event starts nothing and is logged. The `event` input carries the sender (Issue number, Workflow, Stage, outcome), its summary, and its output, redacted as today. `to: source` is allowed in `on_handoff`, `on_cancel`, and an outcome with `ends_attempt`.

Settled by M7-Q36 (completed Attempts) and M7-Q37 to Q39 (events within the same Work Item).

### M7-Q25 Merging is a `github_merge` Stage kind

Answer: "yes"

Clause: Merging is a `github_merge` Stage kind, decided by the coordinator, with outcomes `merged` and `conflicted`; any other failure moves the Work Item to Human Handoff with its cause. This amends M7-Q3's `github_pull_request_merge` action.

### M7-Q26 Merge rules

Answer: "yes"

Clause: The merge uses the Developer App. It merges only the head the latest `review_approved` outcome verified, passing that SHA to GitHub as a precondition. It polls GitHub's `mergeable` within a `deadline`; `false`, or a branch behind a base that requires up-to-date branches, gives `conflicted`. The merge method (`squash`, `merge`, `rebase`) is a required member. The head branch is deleted after the merge.

### M7-Q27 Full re-entry after a conflict

Answer: "yes"

Clause: `merge.conflicted` starts a Developer Stage in the implementing Agent Session; it merges the default branch in, resolves, publishes, and re-enters at `fix.published`: CI, then the integrity and correctness reviews, then the merge.

### M7-Q28 `list_work_items`

Answer: "yes"

Clause: `list_work_items` returns, for each Work Item this Work Item created, newest first: key, Issue number, title, Workflow; Issue open or closed; latest Attempt state (active, idle, waiting for input, Human Handoff with cause, completed, cancelled) and active Stage; and its Change Proposal (number, head, open, merged, or closed), if any. No comments, bodies, or agent outputs.

Amended 2026-12-21 by the orchestrator during S9 delivery: the latest Attempt also shows `state_since`, since when it waits, stopped, or is idle, and in Human Handoff the Stage a resume restarts, so a Dispatcher can tell a slice's new wait or stop from one it already relayed; still no comments, bodies, or agent outputs ([decision 0097 amendment](../decisions/0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md#amendments)).

### M7-Q29 The plan for started Work Items

Answer: "Could we have a place in Omnigrex (in DB?) to keep the plan pinned to one or more work items (original one and then slices) and let the agents in stages and also non-agent stages to access it? That would allow us to give the agent to access it and also to store it in the repo by having a non-agent stage that push it to `main`. I'm just thinking where would it live conceptionally. I see it as accessible by the MCP and the storage to be abstracted. For now the storage in the DB should work. I'm a bit worried about the DB size, but maybe it is not such a big deal and maybe the plan should be only stored in the DB for the time the work items are active."

Settled part: Omnigrex holds the plan, pinned to the Work Item that produced it and to the Work Items started from it; agent Stages read it through MCP and non-agent Stages can use it; storage is abstracted, PostgreSQL for now. The Planner does not commit the plan itself.

Raised by the user: "Should the planner in the design stage create a plan in the repo and merge it to main? That would give the later planners, developers and reviewers (the most important probably) access to the full plan that might be useful. If no how would the be able to see the full plan."

Settled by M7-Q34, Q35, Q42, Q43, Q54, and Q55.

### M7-Q30 `plan-document` template

Answer: "This one seems to depend on what we will decide in Q29 so I do not answer it for now"

Superseded: the milestone publishes its own plan through a Side Pull Request (M7-Q54, Q55); there is no `plan-document` template.

### M7-Q31 Reactivation from completed

Answer: "I don't understand the problem we're trying to solve here."

Settled by M7-Q36.

### M7-Q32 Events from hooks and ending outcomes

Answer: "I think they should always emit events so I can handle them by non-agents stages for example. And I don't see good reasons why they shouldn't be able to trigger the agent stage as well if that's what specifically defined in the workflow."

Settled by M7-Q37, Q38, and Q39.

### M7-Q33 Dependencies

Answer: "create_work_item should have depends_on implemented. Maybe not now, but in the future I would like to be able to start those by the deterministic workflow part. And that requires the knowledge of the dependencies between the items. Would that add a lot for the implementation, or this is a minor just to store this and expect from the agent to add it?"

Settled part: dependencies between started Work Items are recorded so that a later milestone can start them deterministically.

Settled by M7-Q40.

### M7-Q34 Pinned plans and `get_plan`

Answer: "Would the rule 'one level only' stop access from agent in a slice to he full plan and then make impossible for the planner in the slice to create it's own plan? Maybe we need a multi-level plan?"

Settled part: A started Work Item pins its source's latest plan revision by reference at creation; later replanning of the source does not change existing pins. The `get_plan` MCP tool, available to every Role, reads plans with their source, revision, and commit. Non-agent Stages can refer to them. Storage sits behind the store interface, PostgreSQL for now. `CONTEXT.md` gains the term Pinned plan. Nothing is copied. This replaces `include_source_plan`.

Depth settled by M7-Q42.

### M7-Q35 Retention

Answer: "yes"

Clause: Plan revisions are kept as long as their Work Item's records; M7 has no plan-specific retention.

### M7-Q36 No event reactivation of a completed Attempt

Answer: "yes"

Clause: Events do not reactivate a completed Attempt; `omnigrex_event` triggers take no `reactivates`. The `milestone` template's `/omnigrex dispatch` trigger sets `reactivates: [completed]`. (Settles M7-Q31 and the open part of M7-Q24 about completed.)

Placement refined by M7-Q55.

### M7-Q37 `on_cancel` starts no Stage

Answer: "yes"

Clause: `on_cancel` runs actions and may send `to: source`, but starts no Stage of its own Work Item.

### M7-Q38 Ending outcomes start no Stage

Answer: "yes"

Clause: An outcome with `ends_attempt` starts no Stage of its own Work Item; the validation error says to move `ends_attempt` to the last Stage.

### M7-Q39 Human Handoff ends autonomy; `on_limit_exhausted` may route

Answer: "yes"

Clause: `on_handoff` sends only `to: source` events. `on_limit_exhausted` may instead emit an `omnigrex_event` within its Work Item, in which case no Human Handoff happens and the event starts the handling Stage; that Stage's own budget exhaustion hands off as today. (Settles M7-Q32 together with M7-Q37 and Q38.)

### M7-Q40 `depends_on` recorded, not enforced

Answer: "yes"

Clause: `create_work_item` takes `depends_on`, the keys of Work Items the same source already created; it is stored with the link, shown in `list_work_items` and as "Depends on #N" in the new Issue's body, and counts as content for idempotency. In M7 the coordinator does not act on it; deterministic starting on dependencies is a later milestone. (Settles M7-Q33.)

### M7-Q41 Agents trigger Stages only through outcomes

Answer: "yes"

Clause: Omnigrex keeps ignoring events it, bots, and GitHub Apps cause; agents trigger Stages only by declaring outcomes, which M7 extends across Work Items through `to: source` and `create_work_item`.

Raised by the user: "Are we fighting a lot of problem caused the rule that stage cannot be triggered by action of another agent output. I understand this it done to avoid a risk of agent changing the flow, but I think it's a time to weigh risk vs simplification. Maybe it is worth allowing agents action/comments to trigger other stages and that would greatly simplify things. Let's consider that."

### M7-Q42 Pinned plans follow the whole chain

Answer: "Yes"

Clause: At creation a Work Item pins its source's latest own plan revision and inherits every pin the source holds, to the root, at the revisions the source pinned; a source without its own plan passes its chain on unchanged. `get_plan` without arguments returns an index (own revisions and the pinned chain, nearest first, each with Issue, revision, and commit) and the text of the Work Item's own latest plan; a call with a level or revision returns that plan's text. (Settles M7-Q34.)

Which revision counts as the source's latest, and which plan `get_plan` returns by default: M7-Q68.

### M7-Q43 `repository_publish` Stage kind

Answer: "yes"

Clause: A non-agent `repository_publish` Stage writes an Omnigrex-held plan (`pinned_plan` or own `plan`) verbatim to `path` (fixed placeholders such as `{issue}`, `{source_issue}`, `{revision}`) with `message`, commits to the Work Item's branch with the Developer App, and opens or updates its Change Proposal; `published` records the pushed head; a missing plan, invalid path, or refused push hands off with the cause. A plan reaches `main` only through a Change Proposal and a `github_merge` Stage, never a direct push.

Amended by M7-Q54.

### M7-Q44 Where the plan is published

Answer: "I don't fully get how that's supposed to work. Maybe it would be easier to allow multiple change proposals per work items. Do I understand correctly the proposed solution, here is that we first create a work item, then the planner works on it to create the plan, and then we publish it through the PR with the non-agent stage to main. Then the work item is closed. That means we have a closed GitHub issue and the plan on main that was never implemented yet. I'm just thinking if that makes sense. Not that it's something not acceptable, I'm just considering alternatives. The thing that I like less is that now I have to have 2 separate workflows (three in total to finish work). One which will just prepare a plan and put it to the main, and then another one which would start the dispatcher that would read the plan and start dispatching work. So going back to the first milestone/workflow, the one with the planner, would be impossible because that one has the changed proposal and it's completely closed."

Settled by M7-Q54 and Q55; a separate plan Work Item is not pursued.

### M7-Q45 Slice planning gate is a Definition choice

Answer: "That should be configurable, but what you've described should be possible to define on the workflow."

Clause: Whether a slice's planning Stage continues directly into development (`plan.ready`) or waits for a human command is a Definition choice; the shipped `slice` template continues directly.

### M7-Q46 ATDD

Answer: "for ATDD I would like to be able to use another agent profile to work on it. So that means separate stage. It should be a separate agent with session independent from developer agent working on an implementation. Have I made some decision earlier that's against it? Again, that should be configurable - not something that's fixed. Both scenarios for ATDD should be possible with configuration."

Settled part: ATDD can run as its own Stage with its own Agent Profile, whose Agent Session is independent of the implementing Developer's; ATDD inside the development Stage is equally possible; both are configuration only.

Template choice settled by M7-Q53.

### M7-Q47 Documentation review is configurable

Answer: "yes, but again both should be possible with configuration change only"

Clause: The shipped `slice` template has no documentation review Stage, and the correctness reviewer checks documentation for user-facing changes; a separate documentation review Stage with its own profile is possible by configuration only.

### M7-Q48 Qualification

Answer: "I don't understand. Explain me the question on example with pros and cons of possible answers."

Settled by M7-Q60.

### M7-Q49 Cross-Workflow names are checked

Answer: "yes"

Clause: A `started_by` entry naming a Workflow absent from the default branch fails validation; a `create_work_item` call naming a missing Workflow, or one whose `started_by` does not admit the caller's Workflow, is refused with the reason.

### M7-Q50 Templates are defaults; variants are configuration

Source: the user's answers to M7-Q45, Q46, and Q47 ("that should be configurable - not something that's fixed").

Clause: The shipped templates are defaults. Process variants (planning gate or direct, ATDD as its own Stage or inside development, a documentation review Stage or not) need only Definition and Agent Profile changes, never code changes.

### M7-Q51 Where the plan lands

Answer: "Could repository_publish stage create a PR (and automatically merge it if configured like this) without assigning this PR to the work_item as a change proposal? With that the user can decide when it should be published to `main` just by putting the stage in a different place of the workflow definition."

Settled part: The Definition decides when a plan is published, by where it places the `repository_publish` Stage. (Several Change Proposals per Work Item and a separate plan Work Item are not pursued while M7-Q54 is open.)

Settled by M7-Q54.

### M7-Q52 Qualification

Answer: "I'm not sure I understand what the qualification is. If that's the check and the end that everything after all of the slices has been implemented, then I was thinking that the milestone workflow can handle that already. Possibly. That's the planner that prepared the plan should at the end check if everything was implemented accordingly. Would that be possible? Is that worse or better than what you've suggested in (b)?"

Settled by M7-Q60.

### M7-Q53 Separate ATDD Stage in the shipped slice template

Answer: "yes"

Clause: The shipped `slice` template has an `atdd` Stage with its own Agent Profile (Role `DEVELOPER`, own Agent Session); red is verified locally and the failing output goes in its Stage output; the ATDD commit SHA is posted as a comment on the slice Issue for the integrity reviewer; there is no CI red check by default. A CI red check, or ATDD inside development, is configuration only. (Settles M7-Q46.)

### M7-Q54 `repository_publish` opens a side Pull Request

Answer: "yes"

Clause: `repository_publish` pushes to its own branch `omnigrex/issue-<N>/publish-<stage>` with its own marker and opens a side Pull Request that is never the Work Item's Change Proposal: CI gates, review and push triggers, the merge Stage, and the merged-Change-Proposal rule ignore it. With optional `merge: {method, deadline}`, it waits for the base branch's required checks and mergeability, merges only the head it pushed, and deletes the branch; without it, the Stage ends once the PR is open and a human merges it. Its one outcome `published` means merged with `merge` and opened without it; failed checks, a conflict, the deadline, or a refused merge hand off with the cause. A later activation adds a commit to its still-open side PR (never force-pushing) or opens a new one if the earlier was merged or closed; a comment on the Issue links each side PR. It uses the Developer App. `document:` accepts only Omnigrex-held plans. This amends M7-Q43. (Settles M7-Q51: the Definition decides when the plan is published by where it places the Stage.)

Amended 2026-12-21 by Mariusz during S7 delivery: the side branch is `omnigrex/publish/issue-<N>/<stage>`, because git cannot hold the Change Proposal branch `omnigrex/issue-<N>` and `omnigrex/issue-<N>/publish-<stage>` at once.

### M7-Q55 The milestone template publishes the plan after `/omnigrex dispatch`

Answer: "yes. I need good documentation for all these `/omnigrex` command in one place. Make sure this is planned somewhere to document it cleanly in one place."

Clause: In the `milestone` template, `/omnigrex dispatch` starts `publish_plan` (side PR, merge on); its `plan.published` event starts the Dispatcher, which reads the dispatch comment through its `issue` input. `/omnigrex redesign` reruns the Planner; a later `/omnigrex dispatch` publishes the new revision and wakes the Dispatcher; started slices keep their pinned revision. The `reactivates: [completed]` of M7-Q36 sits on the `dispatch` command trigger of `publish_plan`.

### M7-Q56 Decision records land with the implementing slice

Answer: "(a)"

Clause: Each slice records the decisions it implements: the slice Planner names them, the Developer writes the records with the code, and the correctness reviewer checks them against the approved record. Where decisions that no slice implements are recorded depends on M7-Q60.

Decisions that no slice implements: settled by M7-Q60.

### M7-Q57 Grilling skill

Answer: "I thought the grilling skill is already somewhere in the Omnigrex repo. I'm fine with keeping in in the .agents/skills/, but I'd like to avoid duplication. What are the options?"

User: "How is that possible? We even have a licence for mattpocock-grilling because of using grilling. Has it been removed at some point?"

Correction (2026-12-20): Finding: Nothing was removed. Grilling was adapted from Matt Pocock's skill into the Planner's built-in "Omnigrex discovery procedure v2" (`internal/agentinstructions/planner.md`, embedded in the binary; notice in `THIRD_PARTY_NOTICES.md`, license in `third-party/mattpocock-grilling/LICENSE`, separated in #179). A test forbids the core procedure from requiring a repository `grilling` skill. M7-Q57 wrongly said the Planner does not grill; the first M7-Q62 is withdrawn and replaced.

Settled by M7-Q62.

### M7-Q58 The Dispatcher comments only when something changed

Answer: "yes"

Clause: The Dispatcher declares `dispatched` (kind `done`, posts a short status comment) when it started something or noticed a stop, and `waiting` (kind `done`, no comment) otherwise; both leave it idle. Commenting on every wake is configuration only.

### M7-Q59 One place documents every `/omnigrex` command

Source: the user's answer to M7-Q55.

Clause: M7 plans one user-facing page that documents every `/omnigrex` command and Omnigrex label in one place: the built-in collaboration commands, the resume and binding labels, and every trigger command of the shipped templates. Other documents link to it instead of repeating it.

### M7-Q60 The Planner accepts the delivery in the milestone Workflow

Answer: "Sounds good, but I think the CI also covers the heavy gates (e.g., running KVM) so asking human for confirmation and running something like this will not be needed."

Fact checked: `.github/workflows/ci.yaml` runs the KVM jobs (`microsandbox` with `/dev/kvm` and `mise run test-microsandbox`, `deploy-smoke-microsandbox`) on GitHub runners.

Clause: There is no qualification template; M7 ships the `milestone` and `slice` templates. When the Dispatcher sees every started Work Item merged, it emits an event to an `acceptance` Stage run by the Planner profile, continuing the design Agent Session, which checks `main` against the approved record clause by clause and relies on CI on `main` for the gates, heavy ones included. `accepted` publishes a plan revision whose status says delivered and accepted, with its evidence, through a `repository_publish` side PR that ends the Attempt. `gaps_found` publishes a revision with a remaining-work section and wakes the Dispatcher, which starts follow-up slices pinning it; the `acceptance` Stage's budget bounds the loop. Decisions that no slice implements are listed in the accepted plan revision and reach `main` inside the plan. (Settles M7-Q52 and the open part of M7-Q56.)

Corrected by M7-Q66: on a Pull Request CI runs only the `microsandbox` KVM job, while `deploy-smoke`, `deploy-smoke-microsandbox`, and `development-smoke-microsandbox` run only on a push to `main`, so acceptance waits for CI on `main` through a `github_checks` Stage. Closed slices: M7-Q69.

### M7-Q61 Unknown-command feedback lists the Workflow's commands

Answer: "I was thinking only about the built-in commands, but if it's easy to add the ones from the existing/active workflow, then it would be also nice."

Clause: The M7-Q59 page documents the built-in commands and labels and the shipped templates' trigger commands. The feedback for an unknown `/omnigrex` command on an Issue additionally lists the trigger commands of the Work Item's Workflow, with their Stages.

### M7-Q62 No grilling skill; the template asks for the approved record

Answer: "yes"

Clause: M7 adds no repository grilling skill; the Planner's built-in discovery procedure does the grilling. The `milestone` template's design Stage instructions require the plan to end with the approved record: every question by its short reference, the human's answer quoted verbatim, and the clause it settles. The built-in procedure is unchanged. (Settles M7-Q57.)

### M7-Q63 Questions and stops of started Work Items reach the milestone

Answer: "Yes"

Clause: `to: source` events are allowed in the actions of a `needs_human_input` outcome. The `slice` template sends `slice.asks` when a Stage starts waiting for an answer and `slice.stopped` on Human Handoff; the Dispatcher reports both on the milestone Issue with a link and a mention of the milestone's human author, and never answers itself. Humans answer on the slice Issue.

### M7-Q64 Started Work Items appear as GitHub sub-issues

Answer: "yes"

Clause: `create_work_item` also adds the new Issue as a GitHub sub-issue of the source Issue, as presentation only: a failure is logged and never hands off, and PostgreSQL stays the authority. `depends_on` is not mirrored in M7.

### M7-Q65 New domain terms

Answer: "yes"

Clause: `CONTEXT.md` gains Dispatcher (avoid: orchestrator, coordinator, lead), Source Work Item (avoid: parent), Started Work Item (distinct from a Planned Issue; avoid: child, sub-issue, slice), Pinned plan (avoid: copied plan, plan version), and Side Pull Request (never the Change Proposal; avoid: secondary Change Proposal).

### M7-Q66 Acceptance waits for CI on `main` through a `github_checks` Stage on the default branch

Answer: "yes"

Clause: A `github_checks` Stage may set `on: default_branch`, which evaluates the checks of the default branch's head when the activation starts, within its `deadline`, instead of the Change Proposal's. The `milestone` template runs it between the Dispatcher's `all_merged` and `acceptance`; `passed` starts `acceptance`, and `failed` starts `acceptance` with the failing checks in its `event` input, so the Planner can report them as gaps.

Replaces the first M7-Q66, which proposed relying on each slice's CI; the audit found its premises wrong, because the deploy smoke jobs run only on a push to `main`. Section 3.11 names the Dispatcher's outcome `all_resolved`, since M7-Q69 also counts closed slices.

### M7-Q67 Events from Started Work Items are declared and validated across Definitions

Answer: "ye"

Clause: A trigger `omnigrex_event: <name>` with `from: started` subscribes to events that Started Work Items send with `to: source`. Validation, which already covers every Definition at one commit, requires such an event to be emitted with `to: source` by at least one Workflow whose `started_by` admits this Workflow, and the subscribing Stage to be of a budgeted kind. A trigger without `from: started` keeps today's same-Definition rule, and an emitter needs no matching subscriber, since an unsubscribed event is logged (M7-Q24).

### M7-Q68 Pins and `get_plan` follow the latest published plan revision

Answer: "yes"

Clause: A Work Item's current plan is its latest revision that a `repository_publish` Stage published, or its latest revision when none was published. Pins take the source's current plan, and `get_plan` returns its text by default, with the index marking published and unpublished revisions. In the `milestone` template, `gaps_found` also goes through `publish_plan`, so follow-up slices pin the revision with the remaining work.

### M7-Q69 A slice that a human closed counts as resolved

Answer: "yes"

Clause: The Dispatcher counts a Started Work Item as resolved when its Change Proposal merged or a human closed its Issue; it starts acceptance when every Started Work Item is resolved, and asks the milestone's author, through `needs_human_input`, before starting a slice that depends on a closed one.

### M7-Q70 The Dispatcher's Profile sets a limit on slices in flight

Answer: "yes"

Clause: The Dispatcher Profile's instructions set the most Started Work Items in flight, 4 in the shipped Profile; the coordinator does not enforce it.

### M7-Q71 A Started Work Item's Issue shows its binding label, and its link never changes

Answer: "yes"

Clause: Binding through `create_work_item` also shows the Workflow's binding label on the new Issue; re-adding it to a dormant Started Work Item restarts that Work Item with its source link, without a `started_by` check, since the Work Item was admitted when it was created; a link never changes after creation.

### M7-Q72 Closing a source with open Started Work Items posts a built-in comment

Answer: "yes"

Clause: When a Source Work Item's Issue is closed while any of its Started Work Items is open, Omnigrex comments on it with the open Started Work Items and says they stay open, whatever the Attempt's state and the Definition. (Settles the comment of M7-Q17.)

### M7-Q73 Auto-merging on a base branch that requires approving reviews

Answer: "Could we make the reviewer app a possible reviewer that approves and makes the PR possible to automatically merge? Would that require adding write privileges to reviewer app?"

Proposed and not settled: document that `github_merge` and Side Pull Request merges need a base branch without required approving reviews, and let doctor warn otherwise.

Continued as M7-Q74.

### M7-Q74 Merging into a base branch that requires approving reviews

Options put: (a) give the Reviewer App Contents: write, so that GitHub may count its approval; (b) put the Developer App on the bypass list of the approval rule only; (c) work around nothing in M7, so merges into such a branch hand off to a human.

Answer, on option (b): "Wouldn't that mean that developer can merge anything that it wants to merge without any code reviews or anything?"

Answer, after the options were restated with (c) recommended: "(b)"

Clause: On a base branch that requires approving reviews, the repository owner puts the Developer App on the bypass list of the rule that requires approvals only, while required status checks still apply to it. GitHub then enforces no review for Omnigrex's merges, and Omnigrex enforces it: `github_merge` merges only the head a Reviewer approved (M7-Q26), and a Side Pull Request carries only Omnigrex-held text (M7-Q43). The Reviewer App keeps its permissions ([ADR 0005](../adr/0005-use-separate-developer-and-reviewer-github-apps.md)). The "Deliver a milestone" guide shows the setup, and doctor warns when a Definition merges into a default branch that requires approving reviews and doctor cannot confirm that the Developer App may bypass that rule. Accepted risk: an orchestrator bug, or anyone holding the Developer App's private key, can merge an unreviewed Pull Request into such a branch, as already on a branch that requires no approving review.

The bypass setup is amended by M7-Q79.

### M7-Q75 `checks: all` waits for every check on the default branch's head

Answer: "yes"

Clause: A `github_checks` Stage with `on: default_branch` may set `checks: all`, which waits until every check suite on the head has completed and passes only when every check run and commit status succeeded. S10 verifies on a real repository that a GitHub Actions check suite stays in progress until the jobs chained through `needs:` have run. The `milestone` template's `main_checks` uses it, since `checks: required` on `main` selects only `check` and `Website check`, which finish before the deploy gates.

### M7-Q76 A longer deadline on the default branch, and `timed_out` reaches acceptance

Answer: "yes"

Clause: With `on: default_branch`, a `github_checks` deadline may reach 6h; the `milestone` template sets 4h, and its `timed_out` outcome also starts `acceptance`, which reports the unfinished checks as gaps.

### M7-Q77 Rebinding a dormant Started Work Item to another Workflow

Answer: "I don't understand."

Asked again with an example: the Dispatcher starts S3 as #120 in `slice`, linked to milestone #100; S3 stops and goes dormant; a human swaps the binding label to `omnigrex:workflow:feature`.

Answer: "yes"

Clause: A human who rebinds a dormant Started Work Item to another Workflow keeps its source link, so its `to: source` events still reach the source; the new Workflow admits it like any human binding, through `github_label` in its `started_by` or without `started_by`, and otherwise the rebinding is rejected with the reason, as today.

### M7-Q78 Closing a Started Work Item's Issue always wakes the source

Answer: "yes"

Clause: Omnigrex delivers a built-in `work_item.closed` event to the source whenever a Started Work Item's Issue closes, whatever its Attempt's state, and the `slice` template drops `slice.cancelled`.

### M7-Q79 Doctor reports a missing bypass and recommends, without enforcing, the narrow setup

Answer: "I don't want OmniGrex to be strict here. It should have access, and if it doesn't have access, then the doctor should say something is missing. You should also suggest what you've written here as a correct solution, but that should not be forced."

Clause: When a Definition merges into a default branch that requires approving reviews, doctor reports a missing bypass only when the Developer App cannot bypass that requirement; any bypass that lets it merge is accepted. The "Deliver a milestone" guide recommends, without enforcing, the narrow setup: the approval requirement in its own ruleset, with the Developer App's bypass mode set to pull requests only, so it can merge past approvals but never push directly or skip the required checks of another ruleset. (Amends the "approval rule only" setup of M7-Q74, since a ruleset's bypass list covers the whole ruleset.)

## 3. Design

### 3.1 The Dispatcher Role

`DISPATCHER` joins `PLANNER`, `DEVELOPER`, and `REVIEWER` in the Role catalog with the description "Manages Work Items on the human's behalf" (M7-Q18, Q19).
Its built-in Role Policy in `internal/role/policy.go` holds `get_issue`, `list_issue_comments`, `comment_on_issue`, `complete_stage`, the clarification tools (`request_clarification`, `get_collaboration_record`, `assess_human_input`, `resolve_clarification`), `create_work_item`, `list_work_items`, and `get_plan` (M7-Q19, Q34).
It holds no `publish_changes`, `open_pr`, `submit_review`, or Change Proposal read tool, allows no file edits, and discards its workspace (M7-Q19).
A Dispatcher Profile cannot allow `edit` or `write`, as a Reviewer Profile cannot (M7-Q19).
Only this Role holds `create_work_item` (M7-Q11), and no tool lets it resume, answer for, or close another Work Item (M7-Q4).
The outcome kinds `done`, `needs_human_input`, and `blocked` add `DISPATCHER` to their declarers; `plan_published` stays Planner-only (M7-Q21).
A Profile names the model, so a Dispatcher Profile may run a simpler model than the Planner (M7-Q8).

### 3.2 Started Work Items and `create_work_item`

`create_work_item(key, workflow, title, body, labels?, depends_on?)` creates an Issue in the Source Work Item's repository and binds it to the named Workflow in one call (M7-Q12, Q13, Q22).

- `key` names the work within the Source Work Item, such as `S3`; the same key with the same content returns the existing Started Work Item, and with different content (title, body, Workflow, labels, or `depends_on`) the call is refused (M7-Q6, Q22, Q40).
- Before it creates anything, the tool checks the target Workflow on the default branch: a missing Workflow, a `started_by` that does not admit the caller's Workflow, a reached `max_per_source`, a label Omnigrex owns or an indicator, an unknown `depends_on` key, and a body too large to publish are each refused with the reason (M7-Q22, Q23, Q40, Q49).
- The body renders like a Stage output under decision 0093: mentions stay live only for the Source Issue's human participants, `/omnigrex` lines are escaped, and nothing is cut (M7-Q22).
- The new Issue carries a "Started from #N" line, "Depends on #N" lines for its dependencies, the body, and a hidden marker with the Source Work Item and the key (M7-Q22, Q40); the Source Issue gets a comment that links it.
- The coordinator records the link in PostgreSQL, with the Source Work Item, key, Issue number, Workflow, and `depends_on`, and binds the new Work Item directly at the default-branch commit it validated, starting its first Attempt at the Stage of `workflow.started` (M7-Q13, Q22).
  A binding made this way does not pass through a label event, so the rule that Omnigrex ignores events it causes stays unchanged (M7-Q41).
- A retry after a lost response finds the Issue by its marker and the Developer App as author, as `github_issue_create` does, and completes the binding, so a crash between creating the Issue and binding it leaves no unbound Issue (M7-Q6).
- After the link is recorded, the coordinator adds the new Issue as a GitHub sub-issue of the Source Issue; a failure is logged and never hands off (M7-Q64).
- A Work Item has at most one source; a Started Work Item may start others when its Workflow has a Dispatcher Stage and the target Workflow's `started_by` admits its Workflow (M7-Q11, Q14, Q23).
  Links come only from this tool (M7-Q15), only within one repository (M7-Q12), and never change after creation (M7-Q71).
- The coordinator also shows the target Workflow's binding label on the new Issue; the label event this causes is ignored like any event Omnigrex causes, so it binds nothing (M7-Q41, Q71).

When a Source Work Item's Issue is closed while any of its Started Work Items is open, Omnigrex comments on the source Issue with the open Started Work Items and says they stay open, whatever the Attempt's state and the Definition; it closes nothing else (M7-Q17, Q72).

`github_issue_create` and Planned Issues are unchanged (M7-Q13).

### 3.3 `started_by`

A Definition's optional top-level `started_by` lists what may start it (M7-Q23):

```yaml
started_by:
  - github_label
  - workflow: milestone
    max_per_source: 40
```

- Absent, only a human binding label starts the Workflow, which is today's behavior.
- Without `github_label`, a human binding label is rejected with the reason, as other binding rejections are.
- Re-adding the binding label to a dormant Started Work Item restarts it with its source link and without a `started_by` check, since the Work Item was admitted when it was created (M7-Q71).
- A human rebinding of a dormant Started Work Item to another Workflow keeps its source link, and the new Workflow admits it like any human binding, through `github_label` or without `started_by` (M7-Q77).
- `max_per_source` is required on every `workflow` entry and counts every Work Item one Source Work Item created into this Workflow, across all its Attempts.
- A `workflow` entry that names a Workflow absent from the default branch fails validation, so doctor fails and binding is rejected as for any invalid Definition (M7-Q49).

### 3.4 `list_work_items`

`list_work_items` returns, newest first, each Work Item that the calling Work Item created: key, Issue number, title, Workflow, `depends_on`, whether the Issue is open, the latest Attempt's state (active, idle, waiting for input, Human Handoff with its cause, completed, or cancelled) with the active Stage, and the Change Proposal's number, head, and state, if any (M7-Q28, Q40).
It returns no comments, bodies, or agent outputs (M7-Q28).
The Dispatcher reads the state here each time it wakes, so an event only wakes it (M7-Q3, Q24).
On 2026-12-21, during S9, the orchestrator added `state_since` and a Human Handoff's `active_stage` to the latest Attempt it shows ([decision 0097 amendment](../decisions/0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md#amendments)).

### 3.5 Events to the Source Work Item

An `omnigrex_event` action may set `to: source` (M7-Q16, Q24):

```yaml
- omnigrex_event: slice.finished
  to: source
```

- It may stand in the outcome actions of every Stage kind, including an outcome with `ends_attempt` and the waiting actions of a `needs_human_input` outcome, and in `on_handoff` and `on_cancel` (M7-Q24, Q37, Q39, Q63).
- The sender records the event with its outcome; delivery appends it to the Source Work Item's latest Attempt in the source's own transaction, exactly once per event.
- While the source's latest Attempt is active, running, idle, or waiting for an answer, the event queues like any `omnigrex_event`: a newer request for the same Stage supersedes the queued one, and the Stage's budget applies (M7-Q24).
- When the source's latest Attempt is in Human Handoff, completed, or cancelled, or the Work Item has no source, such as a slice a human bound, the event is recorded and logged and starts nothing (M7-Q24, Q36).
- A Definition subscribes to events from its Started Work Items with a trigger that sets `from: started`, such as `{omnigrex_event: slice.finished, from: started}`; only events sent with `to: source` match it, and a trigger without `from: started` matches only events of its own Work Item, as today (M7-Q67).
- Omnigrex itself delivers the built-in event `work_item.closed` to the source whenever a Started Work Item's Issue closes, whatever its Attempt's state; a Definition subscribes to it with `from: started`, and validation requires no emitter for it, as for `workflow.started` (M7-Q78).
- A `from: started` trigger provides the `event` input and never `change_proposal`; it and a same-Work-Item trigger of the same name are separate subscriptions, and at most one Stage holds each.
- Validation, which already covers every Definition at one commit, requires such an event to be emitted with `to: source` by at least one Workflow whose `started_by` admits the subscribing Workflow, and the subscribing Stage to be of a budgeted kind; an emitter needs no subscriber (M7-Q67).
- The subscribing Stage is the one of the source's current Definition snapshot whose `from: started` trigger names the event; an event no Stage subscribes to starts nothing and is logged (M7-Q24, Q67).
- The receiving Stage's `event` input carries the sender, its Issue number, Workflow, Stage, and outcome, with the outcome's summary and Stage output, redacted unless `redact: false` (M7-Q24).
- `omnigrex_event` triggers take no `reactivates`; the `/omnigrex dispatch` command is how a human wakes a completed milestone (M7-Q36, Q55).

Within a Work Item, today's rules stay: `on_handoff`, `on_cancel`, and an ending outcome start no Stage of their own Work Item (M7-Q37, Q38, Q39).
The validation error for an event in an ending outcome says to move `ends_attempt` to the last Stage (M7-Q38).
A `needs_human_input` outcome still emits no event within its Work Item; only `to: source` is new there (M7-Q63).
No event goes from a source down to its Started Work Items (M7-Q16).

### 3.6 Routing an exhausted budget

A Stage's `on_limit_exhausted` may emit an `omnigrex_event` within its Work Item; when it does, no Human Handoff happens and the event activates its subscribing Stage, agent or non-agent (M7-Q39).
The handling Stage may be of any kind (M7-Q39).
A Stage's `on_limit_exhausted` routes at most once per Attempt, so a second exhaustion of the same Stage hands off as today, and the handling Stage's own exhaustion hands off as today (M7-Q39).
`on_limit_exhausted` without such an event behaves as today.

### 3.7 The `github_merge` Stage kind

```yaml
merge:
  kind: github_merge
  method: squash
  deadline: 2h
  status: {github_label: omnigrex:merging}
  triggers:
    - omnigrex_event: review.approved
  outcomes:
    merged: {ends_attempt: true, actions: [{omnigrex_event: slice.finished, to: source}]}
    conflicted: {actions: [{omnigrex_event: merge.conflicted}]}
```

- The coordinator decides the outcome, as for `github_checks`; the Stage runs no agent and has outcomes `merged` and `conflicted` (M7-Q25).
- Like `github_checks`, it takes no `max_activations_per_attempt` or `on_limit_exhausted`, and the existing rule that, among events, only a budgeted Stage's event may activate it bounds its loops; human triggers may activate it too, and `repository_publish` follows the same rule.
- It merges only the head that the Work Item's latest `review_approved` declaration verified, in any of its Attempts unless a later `review_changes_requested` declaration superseded it, and passes that SHA to GitHub's merge API as the expected head (M7-Q26, decision 0099 as amended).
  A Work Item with no such declaration, or a Change Proposal whose head moved since it, hands off with the cause.
- It polls the Pull Request every 15 seconds, as `github_checks` does, until GitHub has computed `mergeable`, within `deadline` (M7-Q26).
- `mergeable: false` gives `conflicted` (M7-Q26).
  Before it merges, the Stage compares the base branch with the approved head itself, whatever `mergeable_state` says: a behind head on a base branch that requires up-to-date branches gives `conflicted`, a behind head on a readable base without the requirement merges, a comparison or policy read that fails for now waits for the next poll, and one that GitHub refuses for good hands off with `MERGE_REFUSED` unless another policy read may still pass, when the Stage waits and a deadline handoff names the refusal (M7-Q25, Q26, decision 0099 as amended).
- `method` is required: `squash`, `merge`, or `rebase`; the head branch is deleted after the merge (M7-Q26).
- It merges with the Developer App, whose documented permissions already allow it (M7-Q26).
- On a base branch that requires approving reviews, the Developer App needs a bypass of that requirement; GitHub then enforces no review for the merge, and the pinned approved head is the review gate (M7-Q26, Q74, Q79).
- Doctor reports a missing bypass when a Definition with a `github_merge` Stage, or a `repository_publish` Stage with `merge`, targets a default branch that requires approving reviews and the Developer App cannot bypass that requirement; any bypass that lets it merge is accepted (M7-Q74, Q79).
- A refused merge, a closed or changed Pull Request, a passed deadline, or a denied permission hands off with the cause (M7-Q25).
- A `conflicted` outcome's event starts a Developer Stage, whose Profile's Agent Participant continues the implementing Agent Session (decision 0082, M7-Q5, Q27).

### 3.8 Pinned plans and `get_plan`

Plan revisions already live in PostgreSQL as the Stage outputs of `plan_published` declarations (migration `000002_stage_output.sql`); M7 adds pins and a read tool, and copies nothing (M7-Q34).

- A Work Item's current plan is its latest revision that a `repository_publish` Stage published, or its latest revision when none was published (M7-Q68).
- When `create_work_item` creates a Work Item, the coordinator pins the Source Work Item's current plan, if any, and every pin the source holds, to the root, at the revisions the source pinned (M7-Q42, Q68).
- A later revision of a source never changes an existing pin; Work Items started after it pin the newer revision (M7-Q34).
- `get_plan`, in every Role's policy, returns without arguments an index of the Work Item's own revisions and its pinned chain, nearest source first, each with its Issue, revision, and commit, and marks each own revision as published or unpublished, plus the text of the Work Item's current plan; with a level or revision it returns that plan's text, one plan per call (M7-Q34, Q42, Q68).
- Storage sits behind the store interface, PostgreSQL for now (M7-Q29).
- Plan revisions and pins are kept as long as their Work Item's records; there is no plan-specific retention (M7-Q35).

### 3.9 The `repository_publish` Stage kind and Side Pull Requests

```yaml
publish_plan:
  kind: repository_publish
  document: plan
  path: docs/plans/milestone-{issue}.md
  message: Add the plan for #{issue}
  merge: {method: squash, deadline: 2h}
  triggers:
    - github_command: dispatch
      reactivates: [completed]
    - omnigrex_event: plan.gaps_found
  outcomes:
    published: {actions: [{omnigrex_event: plan.published}]}
```

- `document` is `plan`, the Work Item's own latest plan revision, or `pinned_plan`, its nearest pinned plan; only Omnigrex-held plans can be published (M7-Q43, Q54).
- `path` and `message` take the fixed placeholders `{issue}`, `{source_issue}`, and `{revision}`; a path outside the repository or otherwise invalid hands off with the cause (M7-Q43).
- The coordinator writes the plan text exactly as stored through the GitHub API with the Developer App, on the branch `omnigrex/publish/issue-<N>/<stage>`, and opens a Side Pull Request with its own marker (M7-Q43, Q54, as amended during S7).
- A Side Pull Request is never the Change Proposal: CI gates, review and push triggers, `github_merge`, and the rule that a merged Change Proposal stops the Work Item ignore it, and a Turn never adopts it (M7-Q54).
- With `merge`, the Stage waits for the base branch's required checks and for mergeability within `deadline`, merges only the head it pushed, and deletes the branch; without it, the Stage ends when the Pull Request is open and a human merges it (M7-Q54).
  A base branch that requires approving reviews needs the bypass of section 3.7 (M7-Q74).
- Its one outcome, `published`, records the head it pushed and the revision it wrote, which, with `document: plan`, becomes the Work Item's current plan (M7-Q68), and means merged with `merge` and opened without it; a missing plan, a refused push, failed checks, a conflict, the deadline, or a refused merge hand off with the cause (M7-Q43, Q54).
- A later activation adds a commit to its still-open Side Pull Request, never force-pushing, or opens a new one when the earlier one was merged or closed; a comment on the Issue links each Side Pull Request (M7-Q54).
- A plan reaches `main` only through a Pull Request, never through a direct push (M7-Q43).

Where the Definition places this Stage decides when a plan is published (M7-Q51).

### 3.10 Commands, feedback, and documentation

One user-facing page documents every `/omnigrex` command and Omnigrex label: the collaboration commands `answer`, `amend`, and `steer`, the labels `omnigrex:run` and `omnigrex:workflow:<name>`, and every trigger command of the shipped templates with what it starts (M7-Q59, Q61).
The other guides link to it instead of repeating it (M7-Q59).
The feedback for an unknown `/omnigrex` command on an Issue keeps naming the collaboration commands and also lists the trigger commands that the Work Item's Workflow subscribes to, each with its Stage (M7-Q61).

`CONTEXT.md` gains five terms (M7-Q65):

- **Dispatcher**: the Role that manages Work Items on the human's behalf. _Avoid_: orchestrator, coordinator, lead.
- **Source Work Item**: the Work Item that started another one. _Avoid_: parent.
- **Started Work Item**: a Work Item that a Dispatcher created and bound through `create_work_item`; distinct from a Planned Issue, which starts no Workflow. _Avoid_: child, sub-issue, slice.
- **Pinned plan**: a plan revision of a Source Work Item, or of one higher in the chain, that a Started Work Item references from its creation. _Avoid_: copied plan, plan version.
- **Side Pull Request**: a Pull Request that a `repository_publish` Stage opens on its own branch, never the Change Proposal. _Avoid_: secondary Change Proposal.

The repository-owner guide gains "Deliver a milestone", which explains the two templates, their Profiles, and how to change them (M7-Q10, Q50), and recommends, without enforcing, the narrow setup for a default branch that requires approving reviews: the approval requirement in its own ruleset, with the Developer App's bypass mode set to pull requests only, so it can merge past approvals but never push directly or skip required checks, verified on a real repository during S9 (M7-Q74, Q79).
On 2026-12-21 that setup was verified on a test repository: the Developer App merged an unapproved pull request, and was refused both a merge past a failing required check and a direct push to the default branch, as [the guide](../repository-owners/deliver-a-milestone.md#merge-into-a-branch-that-requires-approving-reviews) records.

### 3.11 The `milestone` template

```
design (Planner) --designed--> idle
  /omnigrex redesign --> design
  /omnigrex dispatch --> publish_plan (Side Pull Request, merge) --plan.published--> dispatch (Dispatcher)
dispatch <-- slice.finished | slice.asks | slice.stopped | work_item.closed (from: started)
dispatch --all_resolved--> main_checks (github_checks, on: default_branch) --passed | failed | timed_out--> acceptance (Planner)
  accepted   --> publish_final (Side Pull Request, merge) --> COMPLETED
  gaps_found --> publish_plan --plan.published--> dispatch
```

- `design` runs the Planner profile on the built-in discovery procedure, which grills; its instructions require the plan to end with the approved record: every question by its short reference, the human's answer quoted verbatim, and the clause it settles (M7-Q57, Q62).
  Its `designed` outcome (`plan_published`) updates the Issue description and emits no event, so the Attempt goes idle (M7-Q9).
- `/omnigrex dispatch` starts `publish_plan`, whose trigger sets `reactivates: [completed]`; `plan.published` starts the Dispatcher, which reads the dispatch comment through its `issue` input (M7-Q9, Q36, Q55).
- `/omnigrex redesign` reruns `design`; a later `/omnigrex dispatch` publishes the new revision and wakes the Dispatcher, and Started Work Items keep their pins (M7-Q55).
  Until then the published revision stays the current plan, so slices the Dispatcher starts meanwhile pin it (M7-Q68).
- The Dispatcher reads the plan with `get_plan` and the state with `list_work_items`, starts only slices that can start now, in the plan's order, and records `depends_on` (M7-Q20, Q40); its Profile sets the most slices in flight, 4 in the shipped Profile, which the coordinator does not enforce (M7-Q70).
  It counts a slice as resolved when its Change Proposal merged or a human closed its Issue, and asks the milestone's author through `needs_human_input` before starting a slice that depends on a closed one (M7-Q69).
  It declares `dispatched` (kind `done`, with a short status comment) when it started something or saw a question or a stop, and `waiting` (kind `done`, no comment) otherwise; both leave it idle (M7-Q58).
  It relays a slice's question or stop on the milestone Issue with a link and a mention of the milestone's human author, and never answers or resumes a slice itself (M7-Q4, Q63).
- When every Started Work Item is resolved, the Dispatcher's `all_resolved` outcome (kind `done`) starts `main_checks`, a `github_checks` Stage with `on: default_branch`, `checks: all`, and a `deadline` of 4h (M7-Q66, Q69, Q75, Q76).
  `passed`, `failed`, and `timed_out` all start `acceptance`, which runs the Planner profile and so continues the design Agent Session; after `failed` or `timed_out`, its `event` input names the failing or unfinished checks, which the Planner reports as gaps (M7-Q60, Q66, Q76).
  It checks `main` against the approved record clause by clause and relies on CI on `main` for the gates, heavy ones included (M7-Q60).
  `accepted` (`plan_published`) is a revision whose status says delivered and accepted, with evidence and the decisions no slice implemented, published by `publish_final`, whose `published` outcome ends the Attempt (M7-Q56, Q60).
  `gaps_found` (`plan_published`) is a revision with a remaining-work section; its event `plan.gaps_found` starts `publish_plan`, which publishes it and wakes the Dispatcher, which starts follow-up slices that pin it; the `acceptance` budget bounds the loop (M7-Q60, Q68).
- Closing the milestone closes nothing else, and Omnigrex's built-in comment lists the Started Work Items that stay open (M7-Q17, Q72).
- Budgets: `design` 10, `dispatch` 200, and `acceptance` 3 activations per Attempt; with supersession a slice wakes the Dispatcher a few times at most, and `max_per_source: 40` bounds the slices (M7-Q1, Q20).

### 3.12 The `slice` template

```
planning (Planner) --plan.ready--> atdd (ATDD profile) --published--> development (Developer)
development --published--> ci --passed--> integrity_review --approved--> correctness_review --approved--> merge
ci --failed--> ci_fix --fix.published--> ci
integrity_review | correctness_review --changes_requested--> review_fix --fix.published--> ci
merge --merged--> COMPLETED, slice.finished to: source
merge --conflicted--> resolve_conflict (Developer) --fix.published--> ci
```

- `started_by` admits a human binding label and `workflow: milestone` (M7-Q23).
- `planning` reads the slice Issue and the pinned milestone plan and declares `planned` (`plan_published`), a slice plan that names the decisions the slice implements; the outcome posts it as a comment and emits `plan.ready` directly, and later Stages read it with `get_plan` (M7-Q45, Q56); a Definition can gate it on a human command instead (M7-Q45, Q50).
- `atdd` runs its own Profile (Role `DEVELOPER`), with an Agent Session independent of the Developer's: it writes the acceptance scenarios from the plans, verifies locally that they fail for the right reason, commits them alone, opens the Change Proposal, puts the failing output in its Stage output, and posts the commit SHA as an Issue comment (M7-Q46, Q53).
- `development` implements without changing the ATDD commit's tests; the slice records the decisions it implements with the code (M7-Q56).
- `integrity_review` and `correctness_review` run separate Reviewer Profiles in sequence; the integrity reviewer diffs the tests against the ATDD commit, and the correctness reviewer checks the slice against the approved record, its decision records, and the documentation of user-facing changes (M7-Q47, Q53, Q56).
- `resolve_conflict` runs the Developer profile, so it continues the implementing Agent Session; it merges the default branch in, resolves, and re-enters at `fix.published`, so CI and both reviews run again (M7-Q5, Q27).
- Every `needs_human_input` outcome sends `slice.asks` to the source and `on_handoff` sends `slice.stopped`; the built-in `work_item.closed` tells the Dispatcher that a slice's Issue closed (M7-Q37, Q63, Q78).
- Folding ATDD into development, adding a CI red check, or adding a documentation review Stage needs only Definition and Profile changes (M7-Q46, Q47, Q50, Q53).

### 3.13 Agent Profiles

The templates use the existing `planner` and `developer` Profiles and four new ones in `.omnigrex/team/`: `dispatcher` (Role `DISPATCHER`, a simpler model than the Planner's, and a limit of 4 slices in flight (M7-Q70)), `atdd` (Role `DEVELOPER`), `integrity-reviewer`, and `correctness-reviewer` (Role `REVIEWER`) (M7-Q8, Q53).
The existing `reviewer` Profile stays for the other templates.

### 3.14 Checks on the default branch

A `github_checks` Stage may set `on: default_branch` (M7-Q66).

- It evaluates the checks of the default branch's head commit, read when the activation starts, instead of the Change Proposal's, and polls within its `deadline` as today (M7-Q66).
- It needs no Change Proposal, so a Work Item without one, such as a milestone, can run it, and the rule that every trigger carries a Change Proposal head does not apply; the rule that only agent Stages' events activate it still does.
- Its outcomes stay `passed`, `failed`, and optional `timed_out`; the failing checks reach the next Stage in its `event` input, and its events provide no `change_proposal` input (M7-Q66).
- It may set `checks: all`, which waits until every check suite on the head has completed and passes only when every check run and commit status succeeded (M7-Q75).
- Its `deadline` may reach 6h (M7-Q76).
- Without `on`, it behaves as today.

## 4. Audit after the design review

An independent clause audit of this plan on 2026-12-20 checked every clause of section 2 against section 3 and the code.
It found the first M7-Q66 built on two wrong premises, places where section 3 narrowed or contradicted section 2, and gaps the design review had not reached.
Mariusz settled the gaps as M7-Q66 to Q74 in section 2, and section 3 follows them.
The editorial findings were fixed in section 3 without a decision: the recorded head and the missing-plan and refused-push cases of M7-Q43, the slice Planner naming its decisions (M7-Q56), "CI on `main`" in M7-Q60, the nesting wording of M7-Q14, and the slice order of section 6.1.
This plan also makes choices within settled clauses, open to review: the template budgets of section 3.11, unbudgeted `github_merge` and `repository_publish` Stages (section 3.7), routing at most once per Stage per Attempt (section 3.6), and separate subscriptions for `from: started` and same-Work-Item triggers of one event name (section 3.5).

A second independent audit, of the revision with M7-Q66 to Q74, fixed further editorial findings and raised M7-Q75 to Q79, which Mariusz settled in section 2.

## 5. Facts the design relies on

- A Role's MCP tools are its built-in Role Policy in `internal/role/policy.go`; a Profile picks a Role, model, and local permissions but cannot grant MCP tools (`docs/reference/repository-configuration.md`, Agent Profiles).
- `done` is declarable only by `DEVELOPER` and `REVIEWER` (`internal/coordinator/definition/done.go`).
- An `omnigrex_event` resolves its Stage in the same Definition and appends to the same Attempt; `coordinator_events` is keyed by `work_item_id` (`internal/coordinator/engine.go`, `emit`; `internal/store/migrations/000001_baseline.sql`).
- All Stages of a Workflow that name one Profile share one Agent Participant and Agent Session (decision 0082; `internal/coordinator/triggers.go`, `participantFor`).
- The Developer App has write access to contents and Pull Requests; the Reviewer App reads contents (`docs/operators/github-apps.md`; `internal/github/credential.go`).
- The GitHub client has no merge method; only the test fake merges (`internal/github/api.go`; `internal/scenario/fakegithub/pullrequests.go`).
- `mergeable` is read only for CI evidence, and `mergeable_state` is never read (`internal/github/ci_target.go`).
- A Planned Issue's link exists only as GitHub text, its body line, comment, and marker (`internal/provider/github/issue_create.go`).
- Plan revisions are stored with their declarations in `coordinator_activations` (`internal/store/migrations/000002_stage_output.sql`).
- An agent's Issue read tools are scoped to its Work Item's Issue, and its CI tools to its read target (`internal/mcp/github/provider.go`; `internal/mcp/github/tools.go`).
- A Turn on a Work Item whose Change Proposal merged hands off with `CHANGE_PROPOSAL_CHANGED`, and no resume starts an Attempt after the merge (`docs/reference/repository-configuration.md`, Workflow triggers and Resume and reactivation).
- The Planner's built-in discovery procedure is adapted from Matt Pocock's grilling skill, and a test forbids requiring a repository `grilling` skill (`internal/agentinstructions/planner.md`; `internal/agentinstructions/planner_test.go`; `THIRD_PARTY_NOTICES.md`).
- CI runs KVM jobs on GitHub runners; on a Pull Request only `microsandbox` runs, while `deploy-smoke`, `deploy-smoke-microsandbox`, and `development-smoke-microsandbox` run only on a push to `main` (`.github/workflows/ci.yaml`).
- `main` requires the `check` and `Website check` status checks, not up-to-date branches, and no approving review (the repository ruleset).
- A Turn without a Change Proposal reads CI for the default-branch commit it started from (`internal/provider/github/capabilities.go`; `internal/mcp/github/ci_evidence.go`).
- A Definition subscribing to an event that no Stage of the same Definition emits fails validation, and a Stage's default budget is one activation per Attempt (`internal/coordinator/definition/definition.go`).
- GitHub counts approving reviews toward required approvals from people with write permission, documents nothing about GitHub Apps' approvals, and lets a ruleset's bypass list name GitHub Apps; a bypass covers the whole ruleset, its mode is `always`, `pull_request`, or `exempt`, and `current_user_can_bypass` tells the requesting App whether it may bypass (GitHub Docs, "About protected branches", "Available rules for rulesets", and the REST rules reference).
- A Stage output is at most 60,000 bytes; the M6 plan with its record is about 37 KB (`docs/reference/repository-configuration.md`).

## 6. Delivery

### 6.1 Slices

| Slice | Capability | Clauses | Depends on | Acceptance scenarios | Size |
| --- | --- | --- | --- | --- | --- |
| S1 Dispatcher starts a Work Item | `DISPATCHER` Role and policy, outcome declarers, `create_work_item` with idempotent keys and refusals, link storage, direct binding, the binding label on the new Issue and restart by label, `started_by` and its validation, the Dispatcher, Source Work Item, and Started Work Item terms | M7-Q2, Q4, Q6, Q7, Q11 to Q15, Q18, Q19, Q21 to Q23, Q41, Q49, Q65, Q71, Q77 | none | `dispatcher-starts-admitted-work-item`, `relabel-restarts-started-item-with-link`, `rebind-to-other-workflow-keeps-link`, `create-work-item-retry-returns-same-item`, `create-work-item-refuses-changed-content`, `started-by-refuses-unadmitted-workflow`, `started-by-cap-refuses`, `human-label-rejected-without-github-label`, `started-by-unknown-workflow-fails-validation` | L |
| S2 Read and relate Started Work Items | `list_work_items`, `depends_on` storage, validation, and display, sub-issue mirroring, the comment when a source closes with open Started Work Items | M7-Q17, Q28, Q40, Q64, Q72 | S1 | `list-work-items-shows-state`, `closing-source-lists-open-started-items`, `depends-on-unknown-key-refused`, `depends-on-shown-in-issue`, `sub-issue-failure-does-not-hand-off` | M |
| S3 Events to the source | `to: source` delivery, the sender in the `event` input, dropped-event cases, validation of same-Work-Item events and of events from Started Work Items | M7-Q16, Q24, Q36 to Q39, Q63, Q67, Q78 | S1 | `started-item-wakes-source`, `from-started-subscription-validated`, `closed-started-item-wakes-source`, `event-to-handed-off-source-starts-nothing`, `event-without-source-is-logged`, `needs-input-notifies-source`, `ending-outcome-event-names-ends-attempt` | M |
| S4 Route an exhausted budget | `on_limit_exhausted` routing within the Work Item | M7-Q39 | none | `exhausted-budget-routes-to-stage`, `handler-exhaustion-hands-off` | S |
| S5 Merge Stage | `github_merge`, the GitHub merge call, mergeability polling, the pinned head, `conflicted`, handoff causes, branch deletion, the doctor warning for a branch that requires approving reviews | M7-Q5, Q25 to Q27, Q74, Q79 | none | `merge-stage-merges-approved-head`, `merge-stage-refuses-moved-head`, `merge-conflict-returns-to-implementing-session`, `behind-strict-base-is-conflicted`, `doctor-reports-missing-merge-bypass`, `doctor-accepts-any-merge-bypass` | L |
| S6 Pinned plans | pins at creation along the chain, `get_plan` for every Role, the Pinned plan term | M7-Q29, Q34, Q35, Q42, Q65 | S1 | `started-item-pins-source-plan-chain`, `replan-keeps-existing-pins`, `get-plan-returns-index-and-own-plan` | M |
| S7 Side Pull Requests | `repository_publish`, its branch and marker, optional merge, repeat behavior, the published revision as the current plan, the doctor warning for its merges, the Side Pull Request term | M7-Q43, Q51, Q54, Q65, Q68, Q74, Q79 | S5, S6 | `publish-merges-plan-verbatim`, `side-pull-request-is-not-change-proposal`, `republish-adds-commit-to-open-side-pr`, `publish-without-merge-leaves-pr-open`, `publish-missing-plan-hands-off`, `unpublished-redesign-is-not-pinned`, `get-plan-defaults-to-published-revision`, `doctor-reports-missing-publish-bypass` | L |
| S8 Command help | unknown-command feedback lists the Workflow's trigger commands | M7-Q61 | none | `unknown-command-lists-workflow-commands` | S |
| S9 Milestone delivery | `milestone` and `slice` templates, the four Profiles, the commands page, "Deliver a milestone", an end-to-end scenario of a milestone with three slices, one conflict, one question, and one gap | M7-Q1, Q3, Q8 to Q10, Q17, Q20, Q30, Q31, Q32, Q33, Q44 to Q48, Q50, Q52, Q53, Q55 to Q60, Q62, Q63, Q66, Q69, Q70, Q74, Q76, Q78, Q79 | S2 to S8, S10 | `milestone-delivers-three-slices`, `slice-question-relayed-on-milestone`, `acceptance-gap-starts-follow-up-slice`, `redesign-keeps-started-pins`, `closed-slice-counts-as-resolved`, `failed-main-checks-reach-acceptance`, `timed-out-main-checks-reach-acceptance` | L |
| S10 Checks on the default branch | `github_checks` with `on: default_branch`, `checks: all`, and a deadline up to 6h, with a real-repository check of `needs:`-chained jobs | M7-Q66, Q75, Q76 | none | `default-branch-checks-pass`, `default-branch-checks-fail-names-checks`, `checks-all-waits-for-every-suite`, `default-branch-deadline-allows-six-hours` | S |

The acceptance harness is the scenario suite in `internal/scenario`: the configurable coordinator target with the fake GitHub and scripted agents, over PostgreSQL where a slice adds storage.
S1, S4, and S5 start together, with S8 as the fourth; as places free up, S2, S3, and S6 take them once S1 has merged, then S10, then S7 once S5 and S6 have merged, never more than four at once; S9 starts after all others.
The hot spots are the Definition schema and validation (`internal/coordinator/definition`), touched by S1, S3, S4, S5, S7, and S10; the Role Policy, touched by S1, S2, which adds `list_work_items` to the Dispatcher's policy, and S6; doctor, touched by S5 and S7; the MCP tool list, touched by S1, S2, and S6; and migrations, whose numbers are taken in merge order, so a slice renumbers its migration when it merges after another.

### 6.2 Delivery process

Every slice follows the slice delivery process: its own worktree and branch from `main`; ATDD tests written from this plan, red, and committed first; implementation that leaves those tests untouched; independent integrity and correctness reviews against section 2; fix rounds until no important finding remains, with a stop after three; and a draft PR merged after CI passes, with or without per-PR approval as Mariusz authorizes.
`mise run check` and the narrowest tests run for every slice, and `mise run test-integration` for slices that change PostgreSQL or Docker-backed behavior.

## 7. Decision records

- [0097: Let a Dispatcher start Work Items that the started Workflow admits](../decisions/0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md): M7-Q2, Q4, Q6, Q11 to Q15, Q17 to Q19, Q21 to Q23, Q28, Q40, Q49, Q64, Q71, Q72, Q77.
- [0098: Report to the Source Work Item through events and route exhausted budgets](../decisions/0098-report-to-the-source-work-item-through-events.md): M7-Q16, Q24, Q36 to Q39, Q41, Q63, Q67, Q78.
- [0099: Merge Change Proposals through a `github_merge` Stage](../decisions/0099-merge-change-proposals-through-a-github-merge-stage.md): M7-Q5, Q25 to Q27, Q74, Q79.
- [0100: Pin plans by reference and read them through `get_plan`](../decisions/0100-pin-plans-by-reference-and-read-them-through-get-plan.md): M7-Q29, Q34, Q35, Q42, Q68.
- [0101: Publish Omnigrex-held plans through Side Pull Requests](../decisions/0101-publish-omnigrex-held-plans-through-side-pull-requests.md): M7-Q43, Q51, Q54, Q68, Q74.
- [0102: Deliver a milestone through a Dispatcher and accept it by its Planner](../decisions/0102-deliver-a-milestone-through-a-dispatcher-and-accept-it-by-its-planner.md): M7-Q9, Q45 to Q47, Q50, Q52, Q53, Q55 to Q60, Q62, Q66, Q69, Q70, Q75, Q76.
- [0103: Count the Dispatcher Role in a 2150-series target](../decisions/0103-count-the-dispatcher-role-in-a-2150-series-target.md): from S1 delivery, approved by Mariusz on 2026-12-21.

## 8. Out of scope

- A fresh Agent Session per activation, not even as a follow-up (M7-Q10).
- Granting `create_work_item` to other Roles (M7-Q11).
- Work Items in another repository (M7-Q12).
- Linking existing Issues, and tools that act on existing Issues (M7-Q15, Q19).
- Events from a source down to its Started Work Items (M7-Q16).
- Closing Started Work Items when the source closes (M7-Q17).
- A priority field and execution-queue priority (M7-Q20).
- Deterministic starting on `depends_on`, and mirroring it as GitHub's "blocked by" (M7-Q40, Q64).
- Agents triggering Stages through comments or labels (M7-Q41).
- Several Change Proposals per Work Item (M7-Q44, Q51).
- A qualification template (M7-Q60).
- A repository grilling skill and changes to the built-in discovery procedure (M7-Q62).
- Plan-specific retention (M7-Q35).
- A coordinator-enforced limit on Work Items in flight (M7-Q70).
- Giving the Reviewer App write access so that GitHub counts its approvals, merging on a branch that requires approving reviews without the Developer App's bypass, and enforcing the narrow bypass setup (M7-Q74, Q79).
