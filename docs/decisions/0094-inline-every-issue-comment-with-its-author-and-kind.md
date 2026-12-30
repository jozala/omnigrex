---
status: Accepted; supersedes the comment filter clause and the Issue body bound of 0091; amended by 0107
date: 2026-12-15
decision-makers: [Mariusz]
---
# Inline every Issue comment with its author and kind

[Decision 0107](0107-store-the-work-item-conversation.md) amends this record: the comments are read from Omnigrex's stored conversation, the input `issue` is now `work_item`, `list_conversation` replaces `list_issue_comments`, and agents are a kind of author of their own beside human, Omnigrex, and bot.
The author of the description is whoever wrote its current text, also after Omnigrex wrote an earlier one, instead of what a marker in the text says.
The text that the Issue has when it is bound counts as its opener's, whoever edited it before.

## Context
[Decision 0091](0091-complete-stage-inputs-and-the-resume-context.md) inlines only comments by GitHub `User` accounts in the `issue` input and never inlines comments of Apps and bots, Omnigrex's own included.
It applies to inputs the rule that events of Apps and bots never fire a trigger (phase-two Q16).
In the M6 design review the filter was found to hide context without the agent or a human knowing why, including a plan that Omnigrex posts as a comment, and the 8000-character Issue body bound would cut a plan written into the description; Mariusz decided both (M6-Q14, Q23, Q25).

## Decision
The `issue` input inlines every comment, newest first within its 16,000-character budget, and says how many older comments it left out.
Each comment is attributed with its author and its kind: human for a GitHub `User`, Omnigrex for either of the deployment's Omnigrex Apps, and bot for any other App or bot.
The guidance of every Role that takes `issue` says that requirements come from human comments and that bot and Omnigrex comments are context, unless the Stage instructions name an Omnigrex-authored text, such as a plan, as the requirement.
The Issue body is inlined whole, up to GitHub's 65,536-byte maximum, so a plan in the Issue description reaches the prompt whole; the comment budget stays 16,000 characters.
Nothing in an inlined comment is parsed as a command, and triggers are unchanged: events caused by an App, a bot, or Omnigrex still never fire a trigger ([decision 0079](0079-activate-stages-only-through-explicit-triggers.md)).

## Rationale
The filter protected the prompt from echoing Omnigrex's own comments and from bot noise, but attribution and guidance handle the first, and the existing budget, which names how many comments it left out, handles the second.
Seeing Omnigrex's own clarification questions and plans helps an agent more than it misleads it.
Every comment was always readable through `list_issue_comments`, so the filter only hid text from the prompt, not from the agent.

## Consequences
This supersedes the clauses of decision 0091 that never inline comments of Apps and bots and that bound the Issue body at 8000 characters; the rest of 0091 stands, including the resume context, which keeps reporting only User comments (LL5).
Every Stage that takes `issue`, including those of `development.yaml`, sees bot and Omnigrex comments, and noisy bots can push older human comments out of the budget.

## Links
[M6 plan](../plans/omnigrex-2.0-m6-planner.md).
