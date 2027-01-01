---
status: Accepted; amends 0112-store-model-usage-per-turn
date: 2027-01-01
decision-makers: [jozala]
---
# Keep model call timing with usage

## Context
Usage survives Agent Session retention, but the timing needed to distinguish model latency from tools and Turn startup does not.
[W-18](https://github.com/jozala/omnigrex/issues/464) requires durable timing before trend reporting.

## Decision
Keep each finished call's runtime start time and whole-call duration beside its usage in two nullable columns, `started_at` (UTC timestamp) and `duration_ms` (integer milliseconds).
For ordinary assistant calls, project Pi 1.10.0's message `timestamp` and `durationMs` without measuring event arrival.
Pi creates the timestamp before its provider request and measures the response stream from creation to completion with a monotonic clock, including first-token wait and provider retries within that stream.
Keep missing measurements unknown, including historical calls, older images, and responses Pi leaves untimed, rather than backfilling or substituting zero.
Drop invalid timing fields independently without dropping the call or its other measurements.
Replayed events retain the original stored values through the existing call identity and insert-only conflict handling.
No message or tool content joins the stored metadata.

Compaction timing remains unknown: Pi's compaction result exposes summary usage but discards the response timestamps and durations.
A compaction can combine separate conversation and turn-prefix summary calls, so its lifecycle duration is not the duration of one model call.
This record documents why those usage records have no timing; capturing their actual calls would require a separate upstream or runtime instrumentation change.
Failed or rejected calls remain outside usage storage.

## Rationale
Orchestrator receipt times include transport delays and replay, while `message_start` can follow the provider response headers and omit first-token wait.
Pi already supplies the whole-call measurement; another clock in the event projection would be less exact.
Keeping per-call values supports queries by Work Item, Stage, and model without a UI change.

## Consequences
Timing becomes available only after a bundle containing this projection is qualified and explicitly selected, and applies only to Participants using it.
The bundle can include the image changes of issues 459 and 457 together; merging source alone does not update retained Participants.
Unknown counts must stay visible in analysis, and SQL aggregates must not coalesce missing measurements to zero.

## Links
- [Stored usage decision](0112-store-model-usage-per-turn.md)
- [Query call timing](../operators/agent-turn-diagnostics.md#query-model-call-timing)
- [Pi bundle selection](0064-select-production-pi-bundle-explicitly.md)
