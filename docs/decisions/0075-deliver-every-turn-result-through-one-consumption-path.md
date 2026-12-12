---
status: accepted
date: 2026-12-06
decision-makers: [Mariusz]
---
# Deliver every Turn result through one consumption path, refuse busy Sessions, and drain cancelled Turns

## Context
Phase one makes the Agent Turn execution platform usable by a coordinator other than the legacy Workflow coordinator, with neutral ports for Turn submission and result delivery that run on memory and PostgreSQL bindings.
Decision 0074 introduced a durable technical result checkpoint and a result-ready Job per Turn, but the legacy result consumer claimed, heartbeated, and released that Job through generic Job operations, so a second consumption mechanism would have been needed for any other route.
A non-legacy coordinator also needs to submit Turns idempotently, to learn what happens when its Session is still working, and to cancel a Turn without losing effects the Turn already admitted.
The generic MCP gateway's close operation cancels admitted mutations, which turns a cooperative in-flight mutation into an unknown outcome and durable recovery.

## Decision
Result delivery through the neutral `ResultDeliveries` port (claim, heartbeat, release, acknowledge) is the only delivery and consumption path for every route, including the legacy route.
Every route shares one result-ready Job kind, and a claim selects only its own registered route; composition registers its routes with the Store, and startup still refuses pending work on an unregistered route.
Every consumption records one consumption receipt under the exact delivery lease of the result-ready Job.
A non-legacy consumer acknowledges with its receipt, which finishes the Turn, or settles a recovered Turn's recovery, without any Workflow policy.
The legacy consumer claims and releases through the same port but never acknowledges through it: its settlement, terminal corroboration hand-off, or recovery policy records the receipt in the same transaction that commits its business write, fenced by the same delivery lease.
The platform owns durable, idempotent Turn submission: the same request identity with the same canonical request returns the existing acceptance, the same identity with a different request is a conflict, and a new identity on a Session that still has an unfinished Turn is refused as busy and records nothing.
A Turn is unfinished from acceptance until its result is consumed, including recovery and a pending result; queueing of further work stays with coordinators.
A request's capability grant is a set: canonicalization sorts it, so the same names in another order are the same request.
Cancellation is a recorded request, not proof that execution stopped.
Before the execution is claimed, cancellation publishes a cancelled technical result without launching a Runtime Process.
A running execution learns of the request through its lease refresh, keeps its lease, revokes MCP admission, lets already admitted mutations finish, and then publishes its cancelled result.
A request that reaches the execution before it launched, including while the Turn is described, finalizes the same way without launch.
The worker's own shutdown is also a cancellation and drains admitted mutations, as the phase-one platform contract requires; a Turn deadline, lost lease, or failure instead cancels admitted mutations into durable recovery.
After publication, cancellation changes nothing, and repeating it is idempotent.
Issue closure keeps its own stop and settlement ownership and is not expressed through request cancellation.

## Rationale
One delivery path means delivery leases, retries, exhaustion, and closure waits behave the same for every coordinator, and the legacy consumer cannot drift into a private mechanism.
Recording the legacy receipt inside its business transaction keeps the legacy settlement atomic with the acknowledgment, which a separate acknowledgment call after the business commit could not guarantee.
Refusing a busy Session keeps one owner of ordering: the platform never invents a queue whose fairness or priority belongs to coordinator policy.
Draining instead of cancelling admitted mutations on a requested cancellation avoids turning a controlled stop into unknown mutation outcomes and recovery.
Neutral request persistence beside the Workflow-keyed Agent Turn rows was preferred over a new owner schema, because phase two replaces the owner schema anyway.

## Consequences
A non-legacy request is admitted under a legacy owner record in PostgreSQL during phase one; Workflow-keyed persistence of neutral requests is phase-two debt.
Results consumed before this change have no consumption receipt.
A cancelled-before-claim result has no execution provenance, so its checkpoint allows absent execution columns only for that shape.
The legacy consumer no longer reads the Job queue directly; it obtains the delivery lease of a claimed delivery from the Store to fence its reads and consumption.
The gateway has two shutdown operations: close and drain cancels admitted mutations for every ending that is not a cancellation, and drain lets them finish for a cancellation request or worker shutdown.
Worker shutdown changes behavior when another service fails: the process cancels the workers' service context while the gateway lifecycle stays alive, so an in-flight admitted mutation now runs to completion, bounded by its operation timeout, and the Turn publishes a cancelled result, where before the mutation was cancelled and the Turn could go to durable recovery.
The drain choice follows the cause that ended the work, not the error a prompt adapter or MCP transport reports, so a Turn deadline still closes even when the prompt reports a bare cancellation.
Only a non-legacy route may hold a checkpoint without execution provenance or settle a recovery as `RESULT_CONSUMED`; SQL checks keep both out of the legacy route.

## Links
- [Phase-one execution platform plan](../plans/omnigrex-2.0-phase-1-execution-platform.md), sections 6, 7, 11.2, 11.3, and 13, slice S10.
- [Decision 0074](0074-publish-live-turn-results-for-a-registered-consumer.md), whose result checkpoint and result-ready Job this keeps.

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
The legacy route and its consumer were deleted with the legacy coordinator ([decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md)), so the clauses about the legacy consumer's claims, receipts, settlement, and terminal-corroboration hand-off no longer apply; the configurable coordinator consumes every result through `ResultDeliveries` and acknowledges with its receipt.
The phase-two debt of Workflow-keyed persistence is resolved: [decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) keys the platform tables by an opaque owner, which for the configurable coordinator is the Work Item.
