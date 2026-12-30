---
status: Accepted; amends 0094; later changes noted in the record
date: 2026-12-23
decision-makers: [Mariusz]
---
# Store the Work Item conversation and build prompts from it

## Context
Prompts and agents read the comments of the Issue, and after a Human Handoff those of the pull request, live from GitHub ([decision 0094](0094-inline-every-issue-comment-with-its-author-and-kind.md)), and Omnigrex stores only clarification rounds and admitted commands.
A Work Item without an Issue would have no conversation at all.

## Decision
Omnigrex stores one append-only conversation per Work Item and builds the prompt and the resume context from it.
It holds what people and agents say, including human actions, question rounds, outcome summaries, Reviews, and Human Handoff notices.
State changes stay in the coordinator's tables, and Stage outputs and plans are referenced from their activation instead of copied.
Entries written in Omnigrex never change; an edited or deleted GitHub comment updates its entry.
Agents use `get_work_item`, `list_conversation`, and `post_message` instead of the Issue tools, and the input source `issue` becomes `work_item`.
Conversations are kept forever.

## Amendment (2026-12-23)
The implementation settled what the decision left open:
A prompt inlines what people, bots, agents, and Omnigrex wrote, and names an outcome, a Stage output, a plan revision, and a Human Handoff in one line with the tool that reads its text; a Stage still takes the summary and output that started it through its `event` input.
`list_conversation` returns the newest entries whose texts fit 64,000 characters and reads older ones by position.
A comment on a pull request belongs to the conversation when that pull request is the Work Item's Change Proposal, or, while the Work Item has none, when an Omnigrex App opened it for one of the Work Item's agents.
A comment that the conversation already holds stays in it: its edit or deletion on GitHub updates its entry, also when another pull request is the Change Proposal by then.
Whatever in Omnigrex posts a comment for a Work Item records its entry, and a comment of an Omnigrex App with the Work Item's marker is never ingested.
The entry of a Workflow action's comment is the action's own text, without the agent output and Human Handoff cause that the comment includes, since other entries reference those.
What a human does through GitHub becomes an entry when it starts, resumes, closes, or reopens the work or asks for a Stage; a push does not, and a Review is an entry of its own kind ([decision 0109](0109-own-reviews-in-omnigrex.md)).
An edit of the title or the description adds a revision of the Work Item's texts and no entry.
A text that says the same as the current one adds no revision, whenever and wherever it was read, and only moves the time since which the Issue is known to hold it; the one exception is the first event that names the author of a text whose author is unknown.
An edit on GitHub that is delivered after a newer one there becomes a revision before the current one, as [decision 0106](0106-own-work-items-in-omnigrex.md) has it for every text that loses.
The author of the current description is whoever wrote the first of the latest stored revisions that hold it, also when an edit of the title came later; an unknown author gives way to the next named one, even one who only renamed the Issue.
When an edit in between was not stored, an exact restoration of the earlier text therefore keeps that text's first author (accepted, UI-Q42).
GitHub's times have whole seconds, so of two edits within one second whose events arrive in reverse order the older text wins, and Omnigrex writes it to the Issue over the newer one, which stays a revision (accepted, UI-Q42).
A Started Work Item's Issue is read again after the binding, and nothing in that read tells who edited it: the author of such an edit stays unknown when its event came before the Work Item existed, or when something else touched the Issue after it (accepted, UI-Q42).
A comment that Omnigrex posted has no entry when what posted it gave up for good before it recorded the entry (accepted, UI-Q42).
A comment written and deleted before its Work Item exists enters the conversation only when its creation webhook arrives after the binding, and its text is gone once the webhook of its deletion was handled.
Commands in backfilled comments never act.

What a pull request already holds is not copied to the Linked Issue: the comments of people there, and those that agents write with `comment_on_pull_request`.
UI-Q17 speaks of the entries that people write in Omnigrex, and UI-Q33 keeps Reviews on the pull request that holds them, so a copy would only say the same twice.
What people do on GitHub, such as adding a label, closing the Issue, or commenting, is not posted back there either.
The kind and the origin of an entry alone decide whether it is mirrored.

## Amendment (2026-12-24)
A Started Work Item no longer comes from an Issue that is bound and read again: Omnigrex creates the Work Item with its texts first, and its Issue follows ([decision 0106](0106-own-work-items-in-omnigrex.md); UI-Q31).
So the read after the binding is gone, and with it the unknown author of an edit that came before it.
The provider alone decides whether a text that an Issue shows is one that Omnigrex wrote there, for an edit event as after a write, because an Issue shows an agent's text rendered ([decision 0093](0093-show-a-stage-output-on-github-through-definition-actions.md)).
Somebody who saves the Issue without changing such a text therefore adds no revision, and a newer text that waits is still written.
A Workflow action that writes the same text again does add one ([decision 0106](0106-own-work-items-in-omnigrex.md)).

## Rationale
One log of messages and state changes would record state twice, fill prompts with noise, and need filters for mirroring.
Reading both GitHub and an Omnigrex store would give agents two versions of one discussion.
Ignoring edits on GitHub would let agents act on text that its author corrected.

## Consequences
This amends decision 0094: the attribution, the kinds of authors, and the budget stay, and the source changes.
An agent sees a GitHub comment only after its webhook was processed.
Renaming the tools changes every Role Policy and Agent Profile, while the number of tools, and so the series budget of [decision 0103](0103-count-the-dispatcher-role-in-a-2150-series-target.md), stays.

## Links
- [M8 plan, section 2.2](../plans/m8-native-work-items.md#22-conversation), UI-Q6 to Q8, Q17, Q31, Q33, Q42, and Q46
