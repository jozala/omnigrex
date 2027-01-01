---
status: Accepted; amended by 2027-01-01-bound-bootstrap-diagnostics
date: 2026-12-31
decision-makers: [Implementation agent]
---
# Log startup phases without new metric series

## Context
A Turn's startup has parent operation timings but lacks enough detail to distinguish provider reads, workspace locks and Git operations, native provisioning, and repository tool setup.
The [application series budget](../reference/agent-metrics.md#bounded-series-budget) has little remaining headroom.
The coordinator uses a neutral telemetry port, and arbitrary guest stderr can contain repository text or credentials.

## Decision
Record fixed startup phases as structured INFO logs, retaining existing parent operation spans and metrics without expanding their metric vocabulary.
Measure consecutive phases with monotonic elapsed time and buffer only timing metadata until the component returns, including on failure.
Submission attaches the platform-accepted Turn ID to all its phases at that point; rejected submissions retain their request ID without inventing a Turn ID.
Forward repository-environment timing records from guest stderr only through a bounded parser that validates the fixed schema and supplies control-plane correlation fields.
Continue discarding mise output and all other production guest stderr.

## Rationale
Adding each phase to the operation metric allowlist or introducing a phase-labelled histogram would require a substantial series-budget change for detail that the requested single-Turn log query already provides.
Unmetered child operations would add spans and paired start/finish logs without improving that query.
Plain timing metadata keeps the coordinator independent of telemetry providers and adds no subprocesses, provider calls, filesystem probes, or polling to startup.
Buffering lets submission correlate early work without an extra database lookup before a Turn exists.
Forwarding raw stderr would violate the logging safety requirement; accepting arbitrary JSON fields would do the same.

## Consequences
Phase logs become visible on component return rather than while a phase is hung, and can be lost on abrupt process death.
Nested components overlap their parents and must not be summed together.
Guest timings are diagnostic observations, not authority or proof of how many tools mise changed; `install_ran` and the installation outcome distinguish a completed installation command from a skipped one.
Production overhead is bounded clock reads, small allocations, and log serialization; real collector and host I/O costs remain deployment-dependent.

## Links
- [Work Item W-16, Linked Issue 459](https://github.com/jozala/omnigrex/issues/459)
- [Startup diagnostics](../operators/observability.md#turn-startup-durations)
