---
status: accepted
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
Any failure hands off with its cause, and a repeated activation adds a commit to its open Side Pull Request, only while that holds nothing the Stage did not push, or opens a new one.
The Stage never builds on or merges a commit it did not push, so a human recovers a Side Pull Request it cannot merge by closing it and resuming, which publishes the plan anew from the default branch, or by merging it.
A plan reaches `main` only through a Pull Request.

## Rationale
The Definition decides when a plan is published by where it places the Stage, with no extra Issue and no change to what a Change Proposal is.
A deterministic writer cannot alter the approved record, so the merge needs no agent review; that is why only Omnigrex-held plans can be published this way.
A direct push to `main` would need branch-protection bypass and skip CI.

## Consequences
Omnigrex owns a second kind of Pull Request, which no Stage repairs; a failing one waits for a human.

## Links
[M7 plan](../plans/m7-dispatcher.md), [decision 0100](0100-pin-plans-by-reference-and-read-them-through-get-plan.md).
