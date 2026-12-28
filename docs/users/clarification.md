# Questions and instructions

[User guide](README.md) · [Human handoffs](human-handoffs.md) · [Commands and labels](commands.md)

Agents ask when a decision is yours, and you can tell them something at any time.
You do both on the page of the Work Item, or through its Linked Issue with the three commands under [On GitHub](#on-github).

## Answer a question

An agent publishes its questions together, as a round with a name such as `R7`, and then waits.
The Work Item is **Waiting for input**, and Home lists it under **Needs you**.

Choose **Answer** there, or follow **Answer R7** at the top of the page.
Each question takes an option, words of your own, or both.
**Recommended** marks the option that the agent would choose; it is a suggestion and chooses nothing for you.
Options never limit you: write something else when none fits.
A second click on an option takes your choice back.

**Send answers** answers the whole round once.
If you leave questions open, the page names them and asks you first; the agent learns that they are open and may ask again.
It needs an answer to at least one question.

The agent goes on at once, in the same Agent Session, so it remembers what it did.
Nothing times out while it waits.

## Write a comment or an instruction

Both are under **Write** on the page of the Work Item.
They differ in when an agent reads them.

### Give a comment

An agent reads a comment when its next work on the Work Item starts.
You can write one in every state, such as what should change before you choose **Resume**.
After the merge no agent starts any more, so none reads it.
A comment starts nothing and is no answer.

### Give an instruction

An instruction is for the agent that works or waits now.
It reaches a working agent when its current Turn can end, not in the middle of a step, and the agent takes it into account before it finishes its Stage.
Use **Close** when work has to stop at once.

When no agent would read an instruction, there is no button for it, and the page says why.
Write a comment instead, except after the merge, when no agent reads that either.

## Correct what you said

**Amend** in the timeline corrects an answer or an instruction that you gave earlier.
The first text stays in the history, and the agent gets the correction with it.
Your correction can change several earlier decisions; the agent records which.

The button is disabled when no agent would read the correction, for example after the Attempt in which you gave the answer has ended.

## What an agent does with your words

- It reads everything that you sent it before it may finish its Stage, and records what each text changed.
- It interprets your words and does not search for a "yes": an answer that leaves a question open does not settle it.
- When two people disagree, it asks them to agree instead of choosing.
- It checks an old answer against the current code, and may ask again when the code has moved on.
- No answer, instruction, or comment approves a change or resumes a Work Item that [stopped](human-handoffs.md).

Answers to questions of an Attempt that ended do not reach the next one; answer its own questions instead.

## On GitHub

This needs [GitHub collaboration](../operators/github-collaboration.md), a Linked Issue, and write permission in the repository.
Omnigrex shows a question round as a comment on the Issue, with its options after the line "Options:", and the Issue shows `omnigrex:waiting-for-input`.

Write a new comment on the Issue, with the command on its first line and your text below:

```text
/omnigrex answer R7
1. Keep the existing API.
2. I cannot decide the retention period yet; what would help you to find out?
3. The option "Keep the old API", but only for one release.
```

| Command | What it does |
| --- | --- |
| `/omnigrex answer R7` | Answers the round `R7`; one text for the whole round, in which you may answer some of the questions |
| `/omnigrex amend A12` | Corrects your answer or instruction `A12`; Omnigrex named it so when it took it |
| `/omnigrex steer` | Gives an instruction |

Omnigrex comments whether it took your text, and why not, such as when a newer round replaced the one you named.
That is not yet the agent's understanding of it.
It says nothing at all to people without write permission, to bots, and while no Attempt is active.

- Only a new comment works.
  Editing one afterwards changes neither the command nor what the agent received, so amend it instead.
- An ordinary comment is not an answer, but agents read it in the conversation, with your later edits.
- The commands work on the Issue, and not on the Pull Request.

When the label stays without a comment that asks something, GitHub did not take the comment, such as on a locked Issue.
The questions are on the page of the Work Item; without the UI, ask your operator to look for the [mirroring failure](../reference/log-events.md#mirroring-to-github).

The [command reference](../reference/commands.md#work-item-collaboration-commands) has the exact rules.
