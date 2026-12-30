---
status: Accepted; amends 0104
date: 2026-12-23
decision-makers: [Mariusz]
---
# Drop the metric reader's own shutdown cancellation

## Context
`PeriodicReader.Shutdown` cancels the reader's periodic loop before it runs the final flush itself.
A collection that a pending tick starts after that cancellation, or one that has not yet checked its context, then returns a bare `context.Canceled` before touching any aggregation, and the loop passes it to the OpenTelemetry global error handler.
That error never crosses the exporter boundary, so under [record 0104](0104-log-each-failed-telemetry-export-once.md) it was logged as `signal=unknown, stage=unknown, error_kind=cancelled`.
It read as a telemetry failure although nothing failed, and it made `TestPeriodicExportFailureIsLoggedOncePerExport` fail two main-push CI runs on 2026-12-22.

## Decision
The global error handler adds no record when every failure in the error is either already reported at the exporter boundary or exactly `context.Canceled`.
The check walks wrapped and joined errors under the existing bounded walk, without calling `Error`, `Is`, or `As`.
Boundary records are unchanged: a cancelled export, durable-state observation, or shutdown keeps its signal and stage.

## Rationale
In the pinned SDKs a cancellation reaches the global handler only from the reader's own shutdown: exports are reported at their boundary, the durable-state observation logs its own failures and returns nil, and shutdown returns its error to the caller.
The final flush after the cancellation still reports any real failure, so dropping the cancellation loses no failure.
Tolerating the record in the test was rejected because operators would still see a failure that did not happen.
Wrapping the SDK reader to tell its cancellation apart was rejected as more machinery for the same outcome.
Dropping cancellations at the boundaries too was rejected because they cannot tell the reader's own cancellation from a caller's cancelled shutdown, which is a real failure.

## Consequences
A periodic collection that starts as shutdown stops the reader logs nothing.
A shutdown during a running export or durable-state observation can still log `cancelled` at that boundary, plus a second record for the export that follows an observation, although the shutdown flush succeeds.
A deadline, a mixed error with any other unreported failure, or an error whose implementation panics is still logged with unknown signal and stage.
Any later source of `context.Canceled` at the global handler, from the SDK, instrumentation, or Omnigrex code, is dropped too, so review the handler's callers on SDK upgrades.

## Links
- Amends [record 0104](0104-log-each-failed-telemetry-export-once.md).
- [Operator observability](../operators/observability.md#telemetry-sdk-diagnostics)
