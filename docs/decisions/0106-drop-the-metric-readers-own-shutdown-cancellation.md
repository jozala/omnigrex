---
status: accepted
date: 2026-12-23
decision-makers: [Mariusz]
---
# Drop the metric reader's own shutdown cancellation

## Context
`PeriodicReader.Shutdown` cancels the reader's periodic loop before it runs the final flush itself.
A collection that is starting or in progress at that moment returns `context.Canceled`, and the loop passes it to the OpenTelemetry global error handler.
That error never crosses the exporter boundary, so under [record 0104](0104-log-each-failed-telemetry-export-once.md) it was logged as `signal=unknown, stage=unknown, error_kind=cancelled`.
It read as a telemetry failure although nothing failed, and it made `TestPeriodicExportFailureIsLoggedOncePerExport` fail intermittently, which failed two main-push CI runs on 2026-12-22.

## Decision
The global error handler adds no record when every failure in the error is either already reported at the exporter boundary or exactly `context.Canceled`.
The check compares comparable values and walks wrapped and joined errors under the existing bounded walk, without calling `Error`, `Is`, or `As`.
Boundary records are unchanged: a cancelled export, a cancelled durable-state observation, and a cancelled shutdown keep their signal and stage.

## Rationale
At the global handler a pure cancellation comes from the reader's own shutdown: exports are reported at their boundary, the durable-state observation logs its own failures and returns nil, and flushes and shutdown return their errors to the caller.
The final flush after the cancellation still reports any real failure, so dropping the cancellation loses no failure.
Dropping every cancellation, including at the boundaries, was rejected because a caller's cancelled shutdown is a real failure.
Tolerating the record in the test was rejected because operators would still see a failure that did not happen.
Wrapping the SDK reader to tell its cancellation apart was rejected as more machinery for the same outcome.

## Consequences
A shutdown that races a periodic collection logs nothing for that collection.
A deadline, a mixed error with any other unreported failure, or an error whose implementation panics is still logged as unknown.
If a future SDK sends a different kind of cancellation to the global handler, it stays unlogged and must be reviewed on upgrade.

## Links
- Amends [record 0104](0104-log-each-failed-telemetry-export-once.md).
- [Operator observability](../operators/observability.md#telemetry-sdk-diagnostics)
