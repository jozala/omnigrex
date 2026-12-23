---
status: accepted
date: 2026-12-23
decision-makers: [Mariusz]
---
# Own Work Items in Omnigrex and mirror them on an optional Linked Issue

## Context
[ADR 0001](../adr/0001-separate-visible-workflow-and-execution-state.md) makes GitHub the source of truth for Work Items, and [decision 0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md) gives a Work Item one provider that owns its identity.
So no Work Item can exist without a GitHub Issue, and no other place can be the main one to work with it.
Mariusz wants the Omnigrex UI to become that place, with GitHub Issues as an option that the operator chooses.

## Decision
Omnigrex owns every Work Item: its reference `W-<n>`, repository, title, description, conversation, and state.
GitHub has two separate concerns.
As the Code Host it holds the repository, Workflow Definitions, branches, pull requests, checks, and merges, and every Work Item needs it.
As a collaboration integration it mirrors a Work Item on at most one Linked Issue, and one deployment setting turns it off.
An Issue belongs to at most one Work Item.
Human messages and actions, agent messages, question rounds, and Human Handoff notices are always mirrored, while outcome summaries and plans need a `github_comment` action.
Mirroring runs beside the Workflow, and its failure never stops work.
A Definition may always use GitHub collaboration kinds; they are skipped for a Work Item without a Linked Issue.
The database starts from a new baseline, as in [decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md).

## Rationale
A UI that posts to GitHub on a person's behalf would only add a layer on top of GitHub.
A second provider beside GitHub would keep a Work Item in one place and rule out continuing it in the other.
Several Work Items on one Issue were rejected because commands, status labels, and the closing reference of a pull request would not say which one they mean.

## Consequences
This supersedes the part of ADR 0001 that makes GitHub the source of truth for Work Items, findings, and handoffs; PostgreSQL stays the execution ledger.
It amends decision 0087: the neutral boundary stays, and a Work Item has a Code Host and an optional integration instead of one provider.
Omnigrex's database becomes the only complete record of a Work Item, so its backup matters more than before.
Activity missed while the integration is off is not caught up.

## Links
- [M8 plan](../plans/m8-native-work-items.md) and [design record](../plans/native-work-items-and-ui-design-record.md), UI-Q1 to Q3, Q5, Q13 to Q18, Q27, Q31 to Q33, and Q41 to Q43
