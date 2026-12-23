---
status: accepted
date: 2026-12-23
decision-makers: [Mariusz]
---
# Run Workflows one after another on a Work Item and close it after a merge

## Context
A Work Item exists only once a Workflow starts, and it keeps that Workflow until its Issue is closed and reopened.
Planning a Work Item and then developing it with another Workflow therefore needs a second Issue, or closing and reopening the first.
A merged pull request closes the Issue, which closes the Work Item; without an Issue nothing would.

## Decision
A Work Item may exist without a Workflow, shown as "not started".
A person may start another Workflow whenever no Attempt is active, and the conversation, plans, and open Change Proposal carry over.
Omnigrex closes the Work Item when its Change Proposal is merged, after the merge outcome's actions ran.
`close_on_merge: false` in the Workflow Definition turns that off.

## Rationale
Running Workflows in parallel on one Work Item was rejected, because they would share one Change Proposal and one queue; parallel work uses separate Work Items.
Leaving every Work Item open after its merge would fill the overview with finished work.

## Consequences
This amends [decision 0085](0085-reactivate-from-named-states-and-restart-dormant-work-items.md), where only a dormant Work Item could change its Workflow, and [decision 0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md), where only the Issue's closure ended one.
An Idle Attempt is active, so leaving it means closing and reopening the Work Item.
A Work Item whose Change Proposal was merged starts nothing new, because it has one Change Proposal.
Each Workflow keeps its own Participants ([decision 0082](0082-keep-one-participant-per-workflow-and-agent-profile.md)).

## Links
- [M8 plan, section 2.6](../plans/m8-native-work-items.md#26-lifecycle), UI-Q28 to Q30, Q50, and Q55
