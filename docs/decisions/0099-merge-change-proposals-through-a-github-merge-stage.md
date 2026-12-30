---
status: Accepted; amends 0077; amended by 0110; later changes noted in the record
date: 2026-12-20
decision-makers: [Mariusz]
---
# Merge Change Proposals through a `github_merge` Stage

[Decision 0110](0110-run-workflows-one-after-another.md) amends this record: `merged` ends its Attempt at once, so no closure meets a pending completion of it any more, and a merge at a head that nobody approved closes the Work Item instead of handing off.
The rules below apply as they stand to a Workflow with `close_on_merge: false`.

## Context
An autonomous milestone stalls when a human must merge every slice, because later slices depend on earlier ones.
Omnigrex had no merge capability, and a merge conflict needs an agent to resolve it, which an action cannot route to.
Mariusz settled merging in the M7 design review (M7-Q5, Q25 to Q27, Q74, Q79), amending an earlier idea of a merge action (M7-Q3).

## Decision
A `github_merge` Stage kind, decided by the coordinator like `github_checks`, merges the Work Item's Change Proposal with the Developer App.
It merges only the head that the Attempt's latest `review_approved` declaration verified and passes that SHA to GitHub as the expected head (scope amended below).
It polls GitHub's mergeability within a `deadline`; a conflict, or a branch behind a base that requires up-to-date branches, gives the outcome `conflicted` (how behind is decided is amended below), and a merge gives `merged`.
Every other failure hands off with its cause.
The merge method is a required member, and the head branch is deleted after the merge.
In the `slice` template, `conflicted` starts a Developer Stage that continues the implementing Agent Session, and the resolved head goes through CI and both reviews again.

## Rationale
A Stage has outcomes, budgets, and events, so a conflict can return to an agent and the loop stays bounded; an action can only retry or hand off.
Pinning the approved head means nothing unreviewed is merged, whatever was pushed after the approval.
The Developer App already has the permissions to merge, so doctor's exact permission check is unchanged.
A resolved conflict can change behavior or tests, so it is reviewed like any other new head.
Giving the Reviewer App write access so GitHub counts its approval was rejected: it widens that App against [ADR 0005](../adr/0005-use-separate-developer-and-reviewer-github-apps.md), App approvals counting is undocumented, and Side Pull Requests have no reviewer.

## Consequences
Branch protection still applies, and a merge it refuses hands off.
Where approving reviews are required, the Developer App needs a bypass, so the pinned approved head, not GitHub, enforces review; doctor reports only a missing bypass, and the guide recommends a pull-requests-only bypass of an approvals-only ruleset.
An orchestrator bug or a leaked Developer App key could then merge unreviewed work there, as already on branches without required approvals.
The `CHANGE_PROPOSAL_CHANGED` and merged-work rules still end a Work Item whose Change Proposal merged.

## Amendments
2026-12-21: review of the first implementation (M7 slice S5) found the Attempt scope narrower than M7-Q26, which names the head that the latest `review_approved` outcome verified without limiting it to the Attempt.
The Stage now merges the head of the latest `review_approved` declaration across the Work Item's Attempts, unless a later `review_changes_requested` declaration superseded it, so a merge Stage that `omnigrex:run` restarts in a new Attempt after a Human Handoff, such as a merge refused for a missing approvals bypass, merges the approved head instead of handing off for want of an approval.
A head that moved since that approval still hands off, so nothing unreviewed merges.
The supersede rule, by which a later `review_changes_requested` declaration discards an earlier approval, is this refinement's own safeguard and not wording of M7-Q26: the orchestrator decided it during S5 delivery, so that an approval that a later review withdrew can never be merged in a later Attempt.

2026-12-21: the orchestrator decided during S5 delivery, after its review, how a closure of the Issue meets a merge, and this amends the closure rule of [decision 0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md), which cancels an ACTIVE Attempt at once and skips every pending effect except four kinds.
A closure of the Issue while a polling Stage of a kind with closing outcomes, such as `github_merge`, is active defers to that Stage: its next poll runs at once, reads the Issue, merges nothing while the Issue is closed, and decides `merged` only for a Pull Request that GitHub already merged at the approved head.
A closure that meets a pending completion of `merged`, such as one that GitHub's own closing of a referenced Issue caused, completes the Attempt instead of cancelling it, and the actions of `merged` are never skipped.
Every other closure cancels the Attempt as decision 0077 says.
So a merge that landed is recorded and announced, and the Stage starts no merge after it read the Issue closed, with two residuals.
When a read that the deferred poll needs keeps failing until the deadline, a merge that landed can go unrecorded: a failed read of the credential, the Definition snapshot, the approved head, or the Issue hands off with `MERGE_TIMED_OUT` and the closure ends nothing, and a Pull Request read that fails after the Issue read found it closed cancels the Attempt without `merged`.
A poll whose merge landed but whose result a claim takeover discarded relies on the same Pull Request read.
A human who closes the Issue between the Stage's last Issue read and its merge call cannot stop that merge, which is then recorded as `merged`.
Mariusz approved this amendment on 2026-12-21.

2026-12-21: review of S5 found that GitHub's `mergeable_state` does not reliably report a head behind its base, such as when a bypass in mode `always` covers a strict ruleset and GitHub reports `blocked`, and the orchestrator decided during S5 delivery, following M7-Q26, how the Stage tells behind instead.
Before it merges, the Stage compares the base branch with the approved head itself: a behind head on a base that requires up-to-date branches gives `conflicted`, and a behind head on a readable base without the requirement merges.
A read of the classic protection or of the rulesets that finds the requirement decides `conflicted`, whatever the other read failed with.
A comparison or policy read that fails for now, such as for a server error, a rate limit, or a timeout, waits for the next poll, and one that GitHub refuses for good, such as for a denied permission or a missing resource, hands off with `MERGE_REFUSED` and GitHub's refusal, as M7-Q25 says of any other failure, since whether a behind head may merge is then unknown.
A policy read that GitHub refuses for good while another policy read may still pass waits instead, and a deadline handoff then names the refusal.
A base branch that moves between the comparison and the merge call can still let a bypass in mode `always` merge a behind head, a narrow residual.

2026-12-21: review of M7 slice S3 found that a Human Handoff that ends the Stage before the deferred poll runs, such as for an earlier action that failed for good, left the closure ending nothing, so a Started Work Item's source never learned of it, against M7-Q78; the orchestrator decided during S3 delivery how such a closure ends the Work Item.
Such a Handoff reads the Issue again after it and applies its state, so the closure ends the Work Item, which stays in Human Handoff.
The Stage's own `MERGE_TIMED_OUT` Handoff reads the Issue no more, so the first residual above stands as approved.
When the read after the Handoff fails for good, at once for a deleted or transferred Issue or after its retries, the Work Item stays open in Human Handoff on the closed Issue, with a logged effect failure as its only trace, and recovers as after `MERGE_TIMED_OUT`, by reopening and closing the Issue again, a further residual.

## Links
[M7 plan](../plans/m7-dispatcher.md), [decision 0082](0082-keep-one-participant-per-workflow-and-agent-profile.md).
