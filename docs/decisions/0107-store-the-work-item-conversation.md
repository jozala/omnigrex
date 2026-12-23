---
status: accepted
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

## Rationale
One log of messages and state changes would record state twice, fill prompts with noise, and need filters for mirroring.
Reading both GitHub and an Omnigrex store would give agents two versions of one discussion.
Ignoring edits on GitHub would let agents act on text that its author corrected.

## Consequences
This amends decision 0094: the attribution, the kinds of authors, and the budget stay, and the source changes.
An agent sees a GitHub comment only after its webhook was processed.
Renaming the tools changes every Role Policy and Agent Profile, while the number of tools, and so the series budget of [decision 0103](0103-count-the-dispatcher-role-in-a-2150-series-target.md), stays.

## Links
- [M8 plan, section 2.2](../plans/m8-native-work-items.md#22-conversation), UI-Q6 to Q8 and Q46
