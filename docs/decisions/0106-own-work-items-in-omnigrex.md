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

## Amendment (2026-12-23)
The implementation of mirroring settled what the decision left open:
Omnigrex always mirrors the notice of a Human Handoff with its cause and what the blocked agent reported, so the shipped Workflows no longer post it with a `github_comment` in `on_handoff`; a Definition may still add a comment that says something else.
A title, a description, and a state are written as they are now and not as a queue of changes, and the last write wins for the title and for the description each, so an edit of one of them on GitHub keeps a waiting edit of the other.
What Omnigrex adds to an Issue's body follows the description in a block between two hidden markers.
Recording an entry is what posts a message or a question round: the agent's call succeeds then, the comment follows, and a waiting label may show before the comment with the questions.
A temporary failure is tried eight times, one minute to about an hour apart, and holds back the later entries of its Work Item; a definite refusal, or the last try, gives the entry up and goes on, and the failure shows on the Work Item until mirroring works again.
Linking an existing Issue is the one operation that needs GitHub: an Issue that cannot be read, is closed, is a pull request, or belongs to a Work Item is refused, and nothing changes.
A question round that shows a credential of its own Turn is refused, because it is posted when nobody holds that credential any more; a message is recorded without it.
The following cases take the simple option (accepted, UI-Q42).
An entry or a write that was given up is not caught up, though the next write of the title, description, and state carries the current ones.
A comment that somebody writes or edits between the read of an existing Issue and its linking, or on a created Issue before Omnigrex recorded it, does not enter the conversation.
A message that recovery records after a crash loses only the deployment's credentials, and not those of its ended Turn.
A quoted original body that leaves no room under GitHub's limit is cut with a note.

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
