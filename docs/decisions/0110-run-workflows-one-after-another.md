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

## Amendment (2026-12-24)
The implementation settled what the decision left open:
In `started_by`, `human` replaces `github_label` without an alias, and admits a start in Omnigrex and by label alike (UI-Q38).
One set of rules admits a start for the operation in Omnigrex, for the query of the possible actions, and for the binding label.
A binding label of another Workflow is always taken off again when it starts nothing, with one comment that says why; the reason for an active Attempt names it.
The label of the Work Item's own Workflow stays, as before: on an open Work Item it does nothing, and the start in Omnigrex refuses that Workflow with the advice to resume the work.
Starting needs the Definitions of the default branch, so while GitHub cannot be read it shows an error, changes nothing, and can be repeated under its key; the query of the possible actions shows an error then too, or, while an Attempt is active, leaves the starts out.
A start in Omnigrex removes the binding label of the earlier Workflow and adds none.
The `merged` outcome ends its Attempt at once, so that an action that fails for good neither hands the work off nor keeps it open; from then on the Work Item counts as closed for everything that would start work, and it is closed once the actions ran or were given up.
No Stage starts after `merged`, so a Workflow that goes on after its merge needs `close_on_merge: false`.
A merge that Omnigrex did not make is learned from the event of the pull request, and only for the pull request that the Work Item has recorded.
When that event is lost, or the pull request was merged before an outcome recorded it, the Work Item stays open until a person closes it, unless the poll of a merge Stage or a checks Stage finds the merge or GitHub closes the Issue (accepted, UI-Q42).
So it does when a Human Handoff ends a merge Stage between such an event and the poll that the event made due, and the Work Item has no Linked Issue (accepted, UI-Q42).
A person who merges at a head that nobody approved closes the Work Item too, and the Attempt is cancelled instead of handed off.
The Definition of the latest Attempt decides whether a merge closes the Work Item and whether the pull request says `Closes #<n>`; that line names the Issue that was linked when the Turn was requested, so an Issue linked later is closed by Omnigrex alone.
On a Work Item without a Linked Issue, every action on the Issue is skipped and logged, and what Omnigrex would comment there, such as a refusal, stands in the conversation alone.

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
