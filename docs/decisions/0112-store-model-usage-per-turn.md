---
status: Accepted; amends 0039; later changes noted in the record; amended by 2027-01-01-store-model-call-timing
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

## Amendment (2026-12-25)
Omnigrex keeps each finished model call instead of a sum per Turn and model, and adds the calls up when somebody reads them.
An agent event can be read again, and only the identity of each call, which the runner gives once, lets the store count it once; a sum cannot tell whether it holds a call already.
A call belongs to the Turn that Omnigrex claimed, whatever the Runtime Process says, and is stored when it is reported, also after the Turn was cancelled or lost its lease.
A failure to store it is logged and neither fails nor holds up the Turn: the result of the Turn is published first, and what the store is slow to take has five seconds from the end of the prompt.
The calls refer to no Agent Session and no Turn, so retention removes none of them.
A number that cannot be, such as a negative one, is dropped, and the log tells it once for each Turn.
At most 10,000 calls and 20 different models of one Turn are stored, because the Runtime Process chooses how many it reports.
A model without a price has tokens and no cost, and the UI names it beside an amount that leaves it out.
A model that got its price only later has the cost of its priced calls, and no page says that the earlier ones are not in it.
Pi reports no usage of a summary that failed or was aborted, so the amount leaves that out.

## Rationale
Reading usage from the retained Sessions was rejected, because retention deletes them and the history of a Work Item is kept forever.
Prices of Omnigrex's own were rejected, because Pi already has a price list.

## Consequences
This amends decision 0039: usage numbers join the projected metadata, while message and tool bodies stay out.
With a ChatGPT subscription the amount is a list price and not what is paid.

## Links
- [M9 plan, section 2.6](../plans/m9-omnigrex-ui.md#26-usage-and-cost), UI-Q34
