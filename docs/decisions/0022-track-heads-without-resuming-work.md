---
status: accepted
date: 2026-10-07
decision-makers: [Mariusz]
---
# Track Change Proposal heads without resuming work

Originally numbered 0006 on `main`; renumbered 0022 when merging the independently numbered Pi decision records.

## Context
A human push to the current Change Proposal while its Workflow was in Human Handoff had its synchronization rejected, so a later explicit activation scoped its new Agent Turn to the stale stored head and the Turn could not hand off.
Stopping autonomous work must not require retaining stale metadata, while resuming work must never rely on a stale observation.

## Decision
Accept synchronization for the durable current Change Proposal in `NEEDS_HUMAN` as tracking-only: update the stored head, clear mismatched readiness, preserve the Human Handoff reason, resume Role, Stage, budgets, Assignment state, and `omnigrex:needs-human` label, and schedule no Agent Turn, Workflow Attempt, or successor.
Verify every accepted activation that has an existing Change Proposal through the orchestrator GitHub client before Turn creation, using the same path for Issue and current Change Proposal triggers: resolve the durable current association, confirm repository and Pull Request identity, open status, head branch, and base branch, accept a changed commit head, and repair the stale stored head transactionally.
Treat closed or merged Pull Requests, identity changes, branch or base changes, and replacement Pull Requests as actionable Human Handoffs without adopting, reopening, or retargeting.

## Rationale
Tracking-only synchronization follows the first-iteration rule that a returning Developer starts from the current Pull Request head and the review-limit rule that Human Handoff stops autonomous work, without conflating head bookkeeping with authorization to resume.
Reverification at preparation reuses the existing preparation job retry, rate-limit handling, revision and association checks, and Turn fencing instead of adding a second retry system or a background sweep, and it repairs histories whose synchronization was previously rejected or never delivered.
The rejected alternative was allowing synchronization in Human Handoff to schedule work directly, which would resume automation without an explicit human command, and the rejected alternative of trusting webhook payload heads was discarded because Issue triggers carry no Pull Request revision and payloads cannot prove current GitHub state.

## Consequences
Pushes during Human Handoff stay current with no autonomous successor, duplicate deliveries stay harmless, stale chains cannot rewind, and a deferred push followed by a blocked Turn updates tracking without resuming.
Explicit activation after a missed or rejected synchronization creates a fresh Turn scoped to the current GitHub head without requiring another push, across `NEEDS_HUMAN`, `PR_READY`, and reopening, while transient GitHub failures retry within the preparation budget and permanent failures hand off without launching a stale Turn.
Racing observations before commit are discarded and retried, Turns never mutate authority after creation, and prior terminal-intent recovery still requires matching heads.
Historical rejected events and completed Turns are unchanged and deployment alone starts no work; stuck Workflows recover on the next explicit human activation.

## Links
Work Item [issue 71](https://github.com/jozala/omnigrex/issues/71); extends [decision 0021](0021-activate-from-current-change-proposal.md) and [ADR 0001](../adr/0001-separate-visible-workflow-and-execution-state.md).

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
Omnigrex 2.0 provides this decision in the configurable coordinator, and `TestTemplatePushDuringHumanHandoffOnlyTracksTheHead` tests it on the legacy-equivalent template.
A push to the current Change Proposal during a Human Handoff activates no Stage, because the template's `github_push` trigger reactivates only a completed Attempt ([decision 0085](0085-reactivate-from-named-states-and-restart-dormant-work-items.md)): the Work Item stays in Human Handoff with its indicator, and Omnigrex starts no Turn or Attempt and writes nothing to GitHub.
`omnigrex:run` then resumes the interrupted activation in a new Attempt, and Omnigrex reads the Change Proposal from GitHub when it prepares the Turn, so the Turn works on the pushed head without another push.
It replaces the legacy terms of the Decision and Consequences.
Instead of `NEEDS_HUMAN`, `PR_READY`, and a fixed `omnigrex:needs-human` label, the Attempt is in Human Handoff or COMPLETED and shows the indicator that its Definition declares ([decision 0089](0089-declare-state-indicators-in-the-workflow-definition.md)); the template keeps the legacy label names.
Instead of updating a stored head and repairing a stale one transactionally, the Turn request freezes the head that Omnigrex read live when it prepared the Turn.
Instead of preserving the resume Role, Stage, budgets, and Assignment state, the Human Handoff record keeps the interrupted activation, which `omnigrex:run` resumes with fresh budgets; Stage Assignments are gone ([decision 0082](0082-keep-one-participant-per-workflow-and-agent-profile.md)).
A Change Proposal that is closed or merged when Omnigrex prepares the Turn hands the Attempt off, a replaced one fails the Turn request permanently, which also hands it off, and the Turn's checkout refuses a Change Proposal whose base branch is not the default branch; Omnigrex never adopts a replacement, reopens, or retargets it.
