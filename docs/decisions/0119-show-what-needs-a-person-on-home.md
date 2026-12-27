---
status: accepted
date: 2026-12-27
decision-makers: [Mariusz]
---
# Show what needs a person on Home

## Context
The overview lists active Work Items, and the inbox on a page of its own lists those that need a person (UI-Q22, UI-Q23).
Whoever opens Omnigrex sees the overview, which shows neither a Human Handoff nor a completed Work Item whose Change Proposal waits for its merge.
Mariusz needs one place to see what waits for a person now.

## Decision
One page, Home, replaces both.
It lists what needs a person first, the longest wait on top, and the other active Work Items below; Work Items in other states open on request.
A Work Item stands in one of the two lists.
The filters count for both lists, but the number beside Home in the navigation always counts everything that waits, so a filter cannot hide it.
A Work Item whose agent waits for a free place stays in the list of running ones and says so.

## Rationale
Two pages kept the lists simple, but the first page did not answer the first question.
Cards for what needs a person stand out more, but take more space and are harder to scan when many wait.
A group of its own for queued work was rejected, because it would be empty most of the time.

## Consequences
The address `/inbox` goes without a redirect.
The API keeps both of its lists, and Home reads both.
The API has to tell what a Stage waits for, because its state `running` also covers a queued one.
A milestone that waits for its slices still stands among what needs a person, although nobody has to act.

## Links
- [Plan of the redesign](../plans/2026-12-27-ui-redesign.md), RD-3, RD-7, RD-9, and RD-12
- [Design record](../plans/native-work-items-and-ui-design-record.md), UI-Q22 and UI-Q23, which this amends
