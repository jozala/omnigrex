---
status: Accepted; amends 0017-bind-pi-qualification-to-backend-contracts
date: 2026-12-31
decision-makers: [Implementation agent]
---
# Remember successful Microsandbox launch qualifications in memory

## Context

[Work Item W-17](https://github.com/jozala/omnigrex/issues/458) reports a median 6.3 seconds between diagnostic and Turn microVM creation, paid on every launch despite an immutable image and bound resource inventory.
Decision 0017 requires checking that inventory on every launch, including retained Sessions.
The Work Item requests reuse within an orchestrator lifetime, with fresh qualification after an image or inventory change or restart.

## Decision

For Microsandbox Turn launches, remember a successful resource qualification in the long-lived Execution Backend instance.
Key it by the exact digest-pinned image reference, guest OS and architecture, Runtime Profile name selecting the qualification script, and exact bound resource inventory bytes.
Do not key it by Participant, Session, Turn, Profile version, or resource limits: these do not change the fixed launch resource probe.
Different inventory serializations may cause extra qualification, never a false hit.

The Backend instance scopes the native installation, namespace, deployment settings, backend contract, pinned Microsandbox/SDK/firmware, and orchestrator qualification implementation.
These are fixed for its lifetime; replacing the Backend or restarting the orchestrator discards all entries.
Do not support in-place native runtime replacement without an orchestrator restart.
No on-disk pass records or cross-process sharing are introduced.

Share an in-flight qualification for the same key, while allowing waiting Turns to cancel independently.
Only remember success after both qualification and disposable VM cleanup succeed without caller cancellation.
Failures remain retryable and retain existing diagnostic evidence.
Keep exact-image availability and content verification on each launch, and leave explicit repository-environment/doctor diagnostics uncached.
Docker validation is unchanged.

## Rationale

A persistent cache would require invalidation and recovery policy beyond the requested optimization.
Rechecking every Turn repeats expensive VM work without changing the immutable inputs.
Scoping to a Backend avoids maintaining redundant version/configuration keys or trusting mutable installation files as identity.
Caching failures would hide recovery; caching before cleanup would allow later Turns to bypass a failed diagnostic removal.

## Consequences

Warm launches need no diagnostic microVM, while the first launch of each binding still pays its cost.
Successful entries use memory proportional to distinct bindings seen during the process lifetime.
Guest resource corruption outside the immutable-image model may go undetected until an explicit diagnostic or restart; operators must not modify cached image contents in place.
Release qualification, retained Participant bindings, and offline Session recovery rules from decision 0017 remain unchanged.

## Links

- [Bound qualification policy](0017-bind-pi-qualification-to-backend-contracts.md).
- [Operator backend boundaries](../operators/backends.md).
