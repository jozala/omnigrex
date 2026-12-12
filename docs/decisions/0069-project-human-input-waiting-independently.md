---
status: accepted
date: 2026-11-19
decision-makers: [Omnigrex Developer]
---
# Project human-input waiting independently of Stage

## Context

[Work Item 213](https://github.com/jozala/omnigrex/issues/213) needs an Issue-scanning indication of ordinary clarification and exact-plan-confirmation waiting.
The accepted pair P1 requires visibility without changing collaboration authority or continuation semantics.
A settled clarification flag can remain true after accepted input queues continuation, and an external label write can overlap that admission.

## Decision

Project `omnigrex:waiting-for-input` only on the Work Item Issue, outside mutually exclusive Stage labels and independently of CI waiting.
Compute genuine waiting under the Workflow lock from lifecycle, active Attempt and responsible Participant, settled collaboration waiting, verified question or proposed-pair publication, pending input and continuation activity.
Keep the existing scheduling flags unchanged.

Cache the observation solely to detect changes, with a dedicated monotonic presentation revision and a label-only job inserted in the same transaction.
Refresh at collaboration saves, persisted lifecycle decisions and final Turn settlement, after active execution has ended.
Workers recompute current state rather than consuming a payload boolean, and acknowledgement fences include the presentation revision.
Superseded effects retain durable corrective work even when the remote response reported failure.
If an external request returns after its lease is lost, historical attempt provenance supports one idempotent label-only correction after that request, even if a newer worker already finished.
Commit a durable recovery obligation before each label operation; refuse remote writes when that registration fails.
Discharge it only with that request's durable acknowledgement or an atomic return-path correction enqueue.
If the process dies or that transaction fails, ordinary label claims recover expired obligations in bounded batches and schedule current-state probes at most once per minute per obligation.
A successful probe cannot prove an older request stopped writing, so probes continue while uncertainty remains; failed probes retain the existing three-attempt failure/escalation policy instead of receiving new retry budgets.
Obligations from expired corrective attempts remain durable but cannot spawn descendant repairs until their source corrective job succeeds; the late-return enqueue uses the same gate, including after process-death exhaustion.
Migration seeds the ordinary serialized label worker for existing collaboration records, including terminal cleanup, without allocating Agent Turns.
Label-only jobs bypass Stage effects; ordinary jobs reconcile the overlay before preparation deferral or PR-ready validation.

## Rationale

Using `needs-human` or a new Workflow state would misrepresent ordinary discussion.
Projecting the raw wait flag or removing labels in command handlers would miss queued continuations, settlement races and restart recovery.
An unversioned second GitHub writer would allow obsolete additions to overwrite newer removals without fenced correction.
Reusing existing leased effects preserves bounded retries and failure policy.

## Consequences

Accuracy is eventual after external effects settle, not a distributed GitHub/PostgreSQL transaction.
Publication or retry failures remain subject to existing operational recovery rather than spending agent or review budgets merely to refresh labels.
New collaboration and lifecycle persistence paths must preserve the presentation refresh boundary.
An orphaned request can leave an ongoing label-only probe obligation, including after closure, until its return is durably recorded or ordinary history retention removes its source records.
This conservative observation work never restarts an agent or reactivates a Workflow.

## Links

- [Implementation plan](../plans/human-input-waiting.md).
- [Clarification serialization](0055-serialize-work-item-clarification-at-turn-boundaries.md).
- [Paired planning checkpoints](0058-retain-paired-planning-checkpoints-in-collaboration.md).
- [Exact implementation admission](0067-admit-exact-plan-implementation-at-the-first-developer-turn.md).
- [Visible Workflow and execution state](../adr/0001-separate-visible-workflow-and-execution-state.md).

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
Omnigrex 2.0 keeps the rule of this decision: the waiting indication appears only on the Issue, apart from the Stage status, and is computed level-based from genuine waiting for human input.
[Decision 0083](0083-own-workflow-states-and-project-them-on-github.md) and [decision 0089](0089-declare-state-indicators-in-the-workflow-definition.md) replace its mechanism.
The Definition declares the indication as its `states.waiting_for_input` indicator, which the template names `omnigrex:waiting-for-input`, and the provider shows it while an active activation of the active Attempt waits for a human answer.
Instead of a cached observation, a presentation revision, label-only jobs, recovery obligations, current-state probes, and migration seeding, the presentation runs as its own level-based job that recomputes every indicator from the current state, so the next presentation corrects a late or failed label write.
Waiting for exact-plan confirmation no longer exists, because [decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) deleted planning until milestone M6.
