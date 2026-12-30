---
status: Accepted; amends the series target of 0062-sample-mounted-storage-without-fleet-accounting; later changes noted in the record
date: 2026-12-21
decision-makers: [Mariusz]
---
# Count the Dispatcher Role in a 2150-series target

## Context
[Decision 0062-sample-mounted-storage-without-fleet-accounting](0062-sample-mounted-storage-without-fleet-accounting.md) set the reviewed classic-series target to 2050 for one resource identity.
Milestone M7 grew the role-labelled metrics on two axes.
Slice S5 added the `github_merge` Stage's Human Handoff causes `MERGE_REFUSED` and `MERGE_TIMED_OUT`, and slice S1 added the `DISPATCHER` Workflow Role, which every role-labelled metric now carries: the Human Handoff counter and the five Agent Turn step-budget instruments.
The series-budget tests still enumerated four step-budget Role categories and five Handoff role values, so they missed the Dispatcher's series.
Counted from the code, the application now has 260 baseline series (13 causes × 6 roles = 78 Handoff counters), 595 step-budget series (5 Role categories), and 1202 prompt, tool, and storage series for the current tool vocabulary, 2057 in total.
The documented ceiling, which reserves one more MCP tool, is 2093.
Both exceed 2050.

## Decision
Raise the classic-series target to 2150 and count `DISPATCHER` in every series-budget test.
Keep the `role` label on every role-labelled metric.
The 2093-series ceiling leaves 57 backend metadata series.
This amends only the series target of decision 0062-sample-mounted-storage-without-fleet-accounting.

## Rationale
Cutting role cardinality, by folding the Dispatcher into `unknown` or dropping `role` from the step-budget instruments, would keep the old target but drop the per-Role detail operators use to tell a Dispatcher's step-budget pressure or Human Handoffs from a Developer's or Planner's.
The added series are a bounded constant, not a per-Work-Item or per-repository growth.

## Consequences
The series-budget tests enumerate the real label set; a change that adds a Role or Handoff cause to a role-labelled metric adds it to those tests and revises this budget.
Backend metadata headroom shrinks from 89 to 57 series; deployments still inspect actual translation and resource churn.

## Amendments
2026-12-21: during S6 delivery the orchestrator directed recording the series count of slice S6, which adds the MCP tool `get_plan` to every Role ([decision 0100](0100-pin-plans-by-reference-and-read-them-through-get-plan.md)).
Its 18 series on each of the `mcp_server` and `mcp_client` layers make the current vocabulary of 24 MCP tools enumerate 2093 series, the earlier ceiling.
The documented ceiling, which still reserves one more MCP tool, becomes 2129, leaving 21 backend metadata series under the unchanged 2150 target instead of 57.
The next MCP tool beyond the reserved one revises this budget.
2026-12-21: during S2 delivery the orchestrator directed recording the series count of slice S2, which adds the MCP tool `list_work_items` to the Dispatcher ([decision 0097](0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md)), merged after S6.
Its 18 series on each of the `mcp_server` and `mcp_client` layers take the tool that the ceiling reserved, so the current vocabulary of 25 MCP tools enumerates 2129 series, the documented ceiling, leaving 21 backend metadata series under the unchanged 2150 target.
The ceiling reserves no further MCP tool, so the next MCP tool revises this budget.

2026-12-21: during S7 delivery the orchestrator directed recording the series count of slice S7, which adds the `repository_publish` Stage's Human Handoff causes `PUBLISH_REFUSED` and `PUBLISH_TIMED_OUT` ([decision 0101](0101-publish-omnigrex-held-plans-through-side-pull-requests.md)), merged after S2.
The Human Handoff counter grows by 12 series (2 causes × 6 roles), to 272 baseline series and an 867-series step-budget subtotal, so the current vocabulary of 25 MCP tools enumerates 2141 series (867 + 1274), the documented ceiling, leaving 9 backend metadata series under the unchanged 2150 target instead of 21.
The ceiling reserves no MCP tool, so the next Handoff cause, Role, or MCP tool revises this budget.

## Links
- [Application series budget](../reference/agent-metrics.md#bounded-series-budget)
- [Decision 0097: Let a Dispatcher start Work Items](0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md)
- [Decision 0099: Merge Change Proposals through a `github_merge` Stage](0099-merge-change-proposals-through-a-github-merge-stage.md)
- [M7 plan](../plans/m7-dispatcher.md)
