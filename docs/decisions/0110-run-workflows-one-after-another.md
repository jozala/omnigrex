---
status: Accepted; amends 0077, 0078, 0085, and 0099; later changes noted in the record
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
Starting needs the Definitions of the default branch, so while GitHub cannot be read it shows an error, changes nothing, and can be repeated under its key; the query of the possible actions then tells why the starts are missing.
A start in Omnigrex removes the binding label of the earlier Workflow and adds none.
The `merged` outcome ends its Attempt at once, so that an action that fails for good neither hands the work off nor keeps it open; from then on the Work Item counts as closed for everything that would start work, and it is closed once the actions ran or were given up.
GitHub usually closes the Issue with the merge itself; that closure ends nothing while the actions run, whether its event or a poll tells of it, and a closure by a person is only recorded in the conversation.
Somebody who reopens the Issue meanwhile finds it closed again with the Work Item, and the conversation does not name them (accepted, UI-Q42).
A person who closes the Work Item in Omnigrex meanwhile closes it at once, and the actions still run (accepted, UI-Q42).
No Stage starts after `merged`, so a Workflow that goes on after its merge needs `close_on_merge: false`.
A merge that Omnigrex did not make is learned from the event of the pull request, and only for the pull request that the Work Item has recorded.
When that event is lost, or the pull request was merged before an outcome recorded it, the Work Item stays open until a person closes it, unless the poll of a merge Stage or a checks Stage finds the merge or GitHub closes the Issue (accepted, UI-Q42).
So it does when a Human Handoff ends a merge Stage between such an event and the poll that the event made due, and GitHub closed no Issue: the Work Item has none, or the merge went into another branch (accepted, UI-Q42).
When a checks Stage finds the merge before the event does, the conversation does not name who merged (accepted, UI-Q42).
A person who merges at a head that nobody approved closes the Work Item too, and the Attempt is cancelled instead of handed off.
A Work Item that somebody closes and reopens in Omnigrex while the actions of `merged` run is closed again by the event of that merge (accepted, UI-Q42).
The Definition of the latest Attempt decides whether a merge closes the Work Item and whether the pull request says `Closes #<n>`; that line names the Issue that was linked when the Turn was requested, so an Issue linked later is closed by Omnigrex alone.
An Attempt whose Definition keeps the Work Item open takes that line out of the open pull request that an earlier Attempt opened with it, before its first Turn or merge Stage starts, and leaves the rest of the text alone.
It takes out every line that is exactly that line, also one that somebody quoted in a code block (accepted, UI-Q42).
Omnigrex tries that again while GitHub fails, for about two hours, and then goes on without it (accepted, UI-Q42).
That time counts towards the deadline of a Stage that polls GitHub, such as a merge Stage, so such a Stage may hand off instead (accepted, UI-Q42).
In the other direction no line is added, because Omnigrex closes the Work Item and its Issue itself.
While the Workflow keeps the Work Item open, `open_pr` refuses a title or text that closes the Linked Issue.
A closing keyword in a commit message, in a text that a person edited, or in one that an agent wrote while an earlier Workflow closed the Issue still makes GitHub close the Issue, which ends the Work Item (accepted, UI-Q42).
On a Work Item without a Linked Issue, every label and comment action is skipped and logged, also one on the pull request, and what Omnigrex would comment, such as a refusal, stands in the conversation alone; only a Review that a person gives in Omnigrex is still posted on the pull request that it judged ([decision 0109](0109-own-reviews-in-omnigrex.md)).
A label, a command, or `omnigrex:run` on the pull request of such a Work Item does nothing and is logged, while pushes and reviews still count, because they belong to the Code Host.
The Source Work Item hears of `merged` first, then of the end of an Attempt that the merge cancelled, and then of the closing.

## Amendment (2026-12-25, the end of a Change Proposal)
A Work Item records that its Change Proposal was merged or closed, from the event of the pull request, whether or not the Workflow closes the Work Item after a merge, and a reopening takes the record back.
The Inbox needs it to tell a completed Work Item whose Change Proposal is still open, and asks the Code Host nothing.
The `merged` outcome of a merge Stage records the end, too, so that one needs no event.
When the event of the end is lost, or the pull request ended before Omnigrex recorded this, a completed Work Item stays in the Inbox, for a closed pull request until a later event of it or until somebody closes the Work Item, and for a merged one, of which no later event comes, until somebody closes the Work Item (accepted, UI-Q42).
The other way around, a completed Work Item whose pull request is open is missing in the Inbox when the event of a reopening is lost, or when an older closing is processed after it, because GitHub's events carry no order that Omnigrex records (accepted, UI-Q42).
Work that goes on with the pull request heals that: Omnigrex takes the record back whenever it reads as open the pull request with which an Attempt starts, an action runs, or an outcome is declared.
The Inbox knows only a Change Proposal that an outcome or the start of an Attempt recorded, so a completed Work Item is missing there, too, when its pull request was reopened while an agent worked whose outcome verifies none, or when an agent opened one and ended with an outcome of the kind `done` (accepted, UI-Q42).

## Amendment (2026-12-25)
While GitHub cannot be read, only what needs it is not possible (UI-Q41).
The query of the possible actions still answers: an action that needs GitHub is not admissible and says why, and every other one is as always, such as closing, reopening, and an action of an active Attempt whose Stage takes no pull request.
The query leaves nothing out in silence, also when the Definitions of the default branch are invalid: in place of the actions that nobody can tell it has one without a name, with the reason why they are missing.
Without an active Attempt, that concerns the declared actions, too.
During an outage or within a rate limit the reason tells the person to try again; a failure that lasts, such as a missing permission, is one that whoever runs Omnigrex has to look at.

## Rationale
Running Workflows in parallel on one Work Item was rejected, because they would share one Change Proposal and one queue; parallel work uses separate Work Items.
Leaving every Work Item open after its merge would fill the overview with finished work.

## Consequences
This amends [decision 0085](0085-reactivate-from-named-states-and-restart-dormant-work-items.md), where only a dormant Work Item could change its Workflow, and [decision 0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md), where only the Issue's closure ended one.
It also amends [decision 0078](0078-own-workflow-definitions-in-the-repository.md), where a binding lasted until the Workflow ended and another label never switched it, and [decision 0099](0099-merge-change-proposals-through-a-github-merge-stage.md), where `merged` completed the Attempt after its actions and a merge at another head handed off.
An Idle Attempt is active, so leaving it means closing and reopening the Work Item.
A Work Item whose Change Proposal was merged starts nothing new, because it has one Change Proposal; [decision 0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) names what a person can still start while its Attempt is active.
Each Workflow keeps its own Participants ([decision 0082](0082-keep-one-participant-per-workflow-and-agent-profile.md)).

## Links
- [M8 plan, section 2.6](../plans/m8-native-work-items.md#26-lifecycle), UI-Q28 to Q30, Q38, Q42, Q50, and Q55
