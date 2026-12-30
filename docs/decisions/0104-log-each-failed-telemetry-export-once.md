---
status: Accepted; amends 0046; amended by 0113
date: 2026-12-22
decision-makers: [Mariusz]
---
# Log each failed telemetry export once

## Context
[Record 0046](0046-classify-telemetry-failures-without-error-prose.md) accepted that one failed export could produce a signal-specific boundary record and an unknown global record, and kept the errors the exporter wrappers return unchanged.
The OpenTelemetry SDK passes every error an exporter returns to the global error handler, and the metric reader returns its final export's error from shutdown, so each failed export was logged two or three times.
From v1.43.0 the OTLP/HTTP exporters also return a partial-success response as an export error instead of reporting it only to the global handler, which extends the repetition to partial success.

## Decision
The exporter wrappers log a failed export once, with its signal and stage, and return the error wrapped in a marker that unwraps to the original.
The local diagnostic skips an error only when every failure in it carries the marker, and classifies a mixed error from its unmarked failures alone.
An error tree larger than the bounded walk, or one whose implementation panics, counts as not reported and is logged.

## Rationale
The repeated unknown record carried no information the boundary record lacked, and it read as a second failure.
The marker travels with the error value, so it needs no timing and no shared mutable state, which are the deduplication methods record 0046 ruled out and this record still rules out.
Logging only at the global handler with a signal-carrying error was rejected: `ForceFlush` and shutdown return errors to their caller without the handler, so a failure could go unlogged.
Not returning the error from the wrapper was rejected: it would hide failures from the SDK, from shutdown, and from the process exit report.
Wrapping keeps `errors.Is` and `errors.As` working, which is all the SDK uses on an export error.

## Consequences
One failed export gives one `telemetry SDK failure` record, and a `stage=shutdown` record means shutdown itself failed.
The error an exporter wrapper returns is no longer identical to the SDK exporter's error; code that needs the cause must use `errors.Is` or `errors.As`.
The SDK's opt-in self-observability reports the marker type as `error.type` where it derives that attribute from an export error.
The partial-success type inspection of record 0046 stays, and must still be requalified on SDK upgrades.

## Amendments
[Record 0113](0113-drop-the-metric-readers-own-shutdown-cancellation.md) drops the metric reader's own shutdown cancellation at the global handler, which otherwise logged an unknown record when no failure occurred.

## Links
- Amends the duplicate-record and unchanged-returned-error consequences of [record 0046](0046-classify-telemetry-failures-without-error-prose.md).
- [Operator observability](../operators/observability.md#telemetry-sdk-diagnostics)
