---
status: accepted
date: 2026-12-23
decision-makers: [Mariusz]
---
# Store model usage per Turn

## Context
People want to see what a Work Item costs.
Pi records tokens and a cost estimate for each model call in its Session, and the runner's event projection ([decision 0039](0039-project-pi-control-events.md)) drops them.

## Decision
The runner passes on the usage and cost of each finished model call.
Omnigrex stores their sum per Turn and model, whatever the Turn's outcome, and sums them per Stage, Work Item, and repository.
The UI calls the amount an estimate.

## Rationale
Reading usage from the retained Sessions was rejected, because retention deletes them and the history of a Work Item is kept forever.
Prices of Omnigrex's own were rejected, because Pi already has a price list.

## Consequences
This amends decision 0039: usage numbers join the projected metadata, while message and tool bodies stay out.
With a ChatGPT subscription the amount is a list price and not what is paid.

## Links
- [M9 plan, section 2.6](../plans/m9-omnigrex-ui.md#26-usage-and-cost), UI-Q34
