---
status: accepted
date: 2026-12-20
decision-makers: [Mariusz]
---
# Deliver a milestone through a Dispatcher and accept it by its Planner

## Context
M7 ships templates that run the slice-delivery process autonomously: a grilled design, a plan, vertical slices with ATDD, two independent reviews, merges, and a final check.
The choices of where humans stay in the loop and who checks the result are not obvious from the primitives.
Mariusz settled them in the M7 design review (M7-Q9, Q45 to Q47, Q50, Q52, Q53, Q55 to Q60, Q62, Q66, Q69, Q70, Q75, Q76).

## Decision
The `milestone` template grills with the Planner's built-in discovery procedure and ends the plan with the approved record, quoting every answer verbatim.
A human's `/omnigrex dispatch` is the verified approval of the design: it publishes the plan through a Side Pull Request and starts the Dispatcher, which starts ready slices in the plan's order, at most four in flight by its Profile, relays their questions and stops to the milestone's author, and comments only when something changed.
When every slice has merged or a human closed it, a `github_checks` Stage waits for every check on the default branch, up to 4h, and the same Planner accepts the delivery against the approved record, relying on that CI for the gates, and either publishes the plan with a delivered status or a revision with remaining work for the Dispatcher.
The `slice` template plans, runs ATDD in its own Profile and Agent Session, implements, passes CI, integrity review, and correctness review, which covers documentation, and merges; each slice records the decisions it implements.
The templates are defaults: every variant is a Definition or Profile change.

## Rationale
Per-slice CI misses the deploy gates that run only on a push to `main`, and a Planner Turn cannot wait for them.
An agent-declared design approval cannot be verified, while one comment from a human with write permission can.
The author of the intent is the best judge of whether it was delivered, and in the same Workflow the Planner keeps its design session; a separate qualification template would duplicate Stages built for features.
ATDD by a separate agent gives the integrity review a reference written by someone who does not implement.
A comment on every wake of the Dispatcher would bury the milestone Issue.

## Consequences
There is no qualification template and no repository grilling skill.

## Links
[M7 plan](../plans/m7-dispatcher.md), [decision 0092](0092-build-the-planner-from-generic-stage-primitives.md).
