# Stage inputs

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

An agent Stage lists its `inputs`, which its Turn's prompt renders in that order under `Inputs:`, after the Stage and before the outcomes.
An input is the name of a source, a one-member object named after its source with the options `prefix` and `optional`, or a literal text.

```yaml
inputs:
  - work_item
  - change_proposal
  - {comment: {prefix: "The maintainer asks:", optional: true}}
  - {literal: Write the greeting in British English., prefix: "House style:"}
```

| Source | What the prompt carries | Supplied by |
| --- | --- | --- |
| `work_item` | The Work Item's title, who opened it, its whole description with who last wrote it, and its [conversation](work-item-conversation.md), oldest first: the newest whole entries that fit in 16000 characters, each attributed to its author as a human, an agent, Omnigrex, or a bot | Every trigger |
| `change_proposal` | The Change Proposal at the head the Turn works on, or that the Work Item has none | A review or push trigger, a label trigger with `on: change_proposal`, an `omnigrex_action` trigger, or an event that only outcomes verifying a Change Proposal head emit |
| `event` | The triggering `omnigrex_event`, its source Stage and revision, and the producing outcome's summary and Stage output, the output quoted line by line, or, for an event that routes an exhausted budget, why the budget refused the activation; for an event from a Started Work Item, also its name and Workflow, or why a hook or a closure sent it | An `omnigrex_event` trigger |
| `comment` | The text that a person gave the triggering action, which on GitHub is the text after the `/omnigrex <name>` line, at most 4000 characters; without a text, the input says so | An `omnigrex_action` trigger, unless it declares `input: none` |
| `review` | The triggering [Review](work-item-conversation.md#reviews): its author, verdict, judged commit, and text, and its inline comments, each with its file and lines, at most 16000 characters together | A `review` trigger |

A literal, `{literal: <text>}`, renders its text as the Definition writes it, 1 to 4000 characters, and takes `prefix` but not `optional`.
`prefix`, 1 to 4000 characters, renders on its own line before its input and introduces it.
`optional` defaults to `false`: a required input that a trigger of its Stage cannot supply rejects the Definition with an error that names the input and the trigger, in the binding and in `omnigrex doctor`, while an optional input that the trigger did not supply renders nothing.
A source appears at most once in a Stage's inputs.

Every text that a person or an agent wrote is reported text: the prompt quotes it as one string, attributed to its author, so it never forms a line of the prompt and is never read as a command.
A text over its bound is cut from its end, and a line of the prompt says that it was truncated and names the MCP tool that reads the rest: `list_conversation` for an entry of the conversation and a command's text, and `list_reviews` for a Review.
The description has no bound of its own: it is inlined whole, up to GitHub's maximum of 65,536 bytes.
A description is by whoever wrote its current text, and the text that the Issue has at the binding counts as its opener's, whoever edited it before: when that is not the opener, a line says who last wrote it, or that Omnigrex did, through a Workflow action such as a published plan.
The Role guidance on Omnigrex-authored text then applies, so a Stage whose agent should follow such a description names it as the requirement in its instructions.
A description that a human edited after Omnigrex wrote it is that human's description.
The older entries that do not fit their bound are left out whole, and a line says how many and names `list_conversation`.
Every entry is inlined whatever its author, and attributed as human for a GitHub User, agent for the agent of a Turn, by its Agent Profile, Omnigrex for what Omnigrex itself says, and bot for any other App or bot.
The opener is named with the same kind, so a Planned Work Item reads as opened by Omnigrex, and a [Started Work Item](started-work-items.md) as opened by the agent that started it.
The built-in Role guidance tells the agent that requirements come from the description, unless an agent or Omnigrex wrote it, and from what humans say in the conversation, that what bots, agents, and Omnigrex say is context, and that an Omnigrex-authored text, which includes one that an agent wrote, such as a plan or the description of a Started Work Item, is the requirement only when the Stage instructions name it as one.
A comment that starts with `/omnigrex` is inlined like any other comment, as reported text that is never parsed, and the comments of Apps and bots never trigger anything; an answer is delivered to the Turn only through the [collaboration history](commands.md#agent-collaboration-history), and a trigger command's text through the `comment` input.

Omnigrex reads the Work Item, its conversation, and the Review from its own records when the Turn's prompt is rendered, so the prompt shows them as they are recorded when the Turn starts.
The text of a command is stored with the request that the command made, since the webhook carries it, and a literal is part of the Attempt's Definition snapshot.
A newer queued request of a Stage replaces an older one with its own inputs, and a reactivating trigger gives its new Attempt's Stage the trigger's own inputs.

`omnigrex:run` restarts the interrupted activation with the inputs that its trigger supplied, such as the command's text, as [Resume and reactivation](resume-and-reactivation.md) describes, and a refused Stage with the inputs of the trigger that its budget refused.
When the restarted activation lacks a required input other than `change_proposal` that the Stage takes, because its trigger did not supply it, such as after the Definition changed the Stage to require the `comment` input, no Turn runs: the Work Item moves to Human Handoff again with a detail that names the input, and a trigger of the Stage that supplies it, such as a command with `reactivates`, can restart the Stage.
A restarted activation without an open Change Proposal works on none and can open one, as [Resume and reactivation](resume-and-reactivation.md) describes, while any other activation that requires `change_proposal` without one hands off with the cause `CHANGE_PROPOSAL_CHANGED`.
