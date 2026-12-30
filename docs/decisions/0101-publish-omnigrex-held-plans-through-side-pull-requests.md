---
status: Accepted; branch renamed to `omnigrex/publish/w-<n>/<stage>` by 0106; later changes noted in the record
date: 2026-12-20
decision-makers: [Mariusz]
---
# Publish Omnigrex-held plans through Side Pull Requests

## Context
A milestone's plan should land on `main` as a durable record, but the Planner never publishes code, and a Work Item has exactly one Change Proposal.
If the milestone Work Item published its plan as its Change Proposal, the merge would end the Work Item, because a Turn on a merged Change Proposal hands off and nothing resumes it.
A separate Work Item only to publish the plan would leave a closed Issue for a plan nobody had implemented yet, and several Change Proposals per Work Item would redefine the concept across the coordinator.
Mariusz proposed and settled the solution in the M7 design review (M7-Q43, Q51, Q54, Q68, Q74).

## Decision
A `repository_publish` Stage kind writes an Omnigrex-held plan, the Work Item's own or its nearest pinned plan, verbatim to a configured path through the GitHub API with the Developer App.
It pushes to its own branch and opens a Side Pull Request with its own marker, which is never the Change Proposal: CI gates, review and push triggers, `github_merge`, and the merged Change Proposal rule ignore it.
With `merge` configured, it waits for the required checks and merges only the head it pushed, which on a branch that requires approving reviews needs the Developer App's bypass of [decision 0099](0099-merge-change-proposals-through-a-github-merge-stage.md); without it, a human merges.
The revision it publishes becomes the Work Item's current plan for pins and `get_plan`.
Any failure hands off with its cause, and a repeated activation adds a commit to its open Side Pull Request or opens a new one (scope amended below).
A plan reaches `main` only through a Pull Request.

## Rationale
The Definition decides when a plan is published by where it places the Stage, with no extra Issue and no change to what a Change Proposal is.
A deterministic writer cannot alter the approved record, so the merge needs no agent review; that is why only Omnigrex-held plans can be published this way.
A direct push to `main` would need branch-protection bypass and skip CI.

## Consequences
Omnigrex owns a second kind of Pull Request, which no Stage repairs; a failing one waits for a human.

## Amendments
2026-12-21: review of the first implementation (M7 slice S7) found that a resumed Stage built on and merged commits that a human had pushed to its Side Pull Request, against "merges only the head it pushed" (M7-Q54) and "a Side Pull Request carries only Omnigrex-held text" (M7-Q74).
The orchestrator decided during S7 delivery, following those clauses, that the Stage builds on, waits for, and merges only a head that an activation of the Stage recorded, in any Attempt whose Definition makes it a publishing Stage.
The one head it accepts without a record has the exact shape and message of its own write whose response GitHub lost: one commit, whose message is exactly the Stage's rendered message, on a single parent that the Stage recorded or that the default branch holds, which adds or modifies only the plan's file, with the plan as its content.
The rule accepts such a commit whoever pushed it: GitHub documents that it signs a commit an App makes through its API, but not whom it records as committer, and whoever creates a commit asserts its author, so neither proves that the Developer App wrote it; such a commit still carries only the plan and the Stage's message (M7-Q74).
A later amendment of the same day replaces this lost-write rule.
Every other head hands off with `PUBLISH_REFUSED`, so a human recovers by closing the Side Pull Request and resuming, which publishes the plan anew from the default branch, or by merging it and then resuming.
That resume ends `published` only when what was merged holds the plan unchanged; otherwise it publishes the stored plan anew and replaces the human's change, so a human who wants another plan replans instead.
GitHub's "Update branch" merge commit is refused too, which the same recovery covers.

2026-12-21: Mariusz decided during S7 delivery that the Side Pull Request branch is `omnigrex/publish/issue-<number>/<stage>` instead of `omnigrex/issue-<number>/publish-<stage>`, because git cannot hold the Change Proposal branch `omnigrex/issue-<number>` and a branch under it at once, so a Work Item with both a Change Proposal and a publish Stage could not create its Side Pull Request on GitHub.
The marker operation `publish-<stage>` is unchanged.

2026-12-21: review of S7 found that a Stage `message` with a GitHub closing keyword before an Issue reference, such as `Fix #{issue}`, would close that Issue when the commit reaches the default branch, which cancels a Work Item.
The orchestrator directed during S7 delivery that such a message rejects the Definition, so a Side Pull Request's commit never closes an Issue (M7-Q74).

2026-12-21: review of S7 found that the lost-write rule above lets the Stage merge a human's commit of the Stage's exact shape and message, so "merges only the head it pushed" (M7-Q54) did not hold exactly; it also found that a ruleset's or push protection's refusal, which GitHub answers with 409, waited for the deadline instead of handing off.
The orchestrator decided during S7 delivery to replace the lost-write rule: the Stage records each commit before the branch points at it, and builds on and merges only recorded heads.
It writes in two polls through the git data API: the first creates the commit on the branch's head, or on the default branch's head for a new branch, without moving any branch, and records it; a later poll moves the branch to it without force, or creates the branch at it.
A lost response then leaves at most a commit that no branch reaches, or the branch at the recorded commit, so no unrecorded head needs to be accepted, and every head that no activation recorded hands off with `PUBLISH_REFUSED`, whatever it holds.
Recorded heads are those an activation of the Stage pushed and the commits that any activation of the Stage recorded before its branch pointed at them, so a resume trusts a commit whose branch update or Side Pull Request opening GitHub lost on the poll at the deadline.
A branch that moved between the two polls to a head the Stage recorded gets the commit created again on that head; one that moved anywhere else hands off.
A refusal of any of these writes that is not temporary, such as a ruleset's or push protection's, for example with 403, 404, 409, or 422, hands off at once with GitHub's answer, except two 422 answers: a branch update that is no fast-forward, which builds the commit again or hands off as above, and "Reference already exists" on the branch's creation, which waits or hands off for a name conflict.

2026-12-23: [decision 0106](0106-own-work-items-in-omnigrex.md) (UI-Q32) renames the Side Pull Request branch to `omnigrex/publish/w-<n>/<stage>`, and the Change Proposal branch to `omnigrex/w-<n>`, after the reference of the Work Item instead of the number of its Issue.

## Links
[M7 plan](../plans/m7-dispatcher.md), [decision 0100](0100-pin-plans-by-reference-and-read-them-through-get-plan.md).
