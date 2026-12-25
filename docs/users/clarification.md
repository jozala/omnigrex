# Answer questions and steer active work

[User guide](README.md) · [Human Handoffs](human-handoffs.md) · [Commands and labels](commands.md)

This guide explains the collaboration commands `/omnigrex answer`, `/omnigrex amend`, and `/omnigrex steer`; [Commands and labels](commands.md) lists them with every other `/omnigrex` command and Omnigrex label.
You can also answer, amend, and steer on the page of the Work Item in [Omnigrex itself](../reference/repository-configuration.md#acting-in-omnigrex-itself), which needs no repository role; it has a form for the questions only while the agent that asked them waits.

A Developer, Reviewer, Planner, or Dispatcher Turn can publish a question round on the Work Item, which Omnigrex shows on its Linked Issue, and wait for the answer by declaring its Stage's `needs_human_input` outcome.
The Issue may show `omnigrex:waiting-for-input` a moment before the comment with the questions appears.
When GitHub fails for a while, the comment follows later; when GitHub refuses it for good, such as on a locked Issue, or fails for more than about two hours, it never appears, while the Work Item keeps the questions and waits.
If the label stays without a comment, unlock the Issue if it is locked, and ask the operator to look for the [mirroring failure](../observability/application.md) in the log and to read the questions where that page says; you can then answer the round by its identifier as usual.
Only a Stage that defines such an outcome can ask; elsewhere the agent goes on without asking.
The Stage then waits without a running Turn and continues in a new Turn of the same Agent Session, with the answer delivered, as soon as an answer is accepted.
If that Turn fails for an infrastructure cause and is retried, the retry receives the same answer.
A round identifies individual questions and shows the exact round identifier to answer, for example `R7`.
These short references are permanent within the Work Item; they are not shortened UUIDs or GitHub comment numbers.
A question may offer options, which the comment lists after the line "Options:"; if the agent recommends one of them, "(recommended)" follows it.
The options are suggestions and never limit your answer: name one, change it, or write something else.
A recommendation is not an answer: a question you leave open stays open, and neither Omnigrex nor the agent takes the recommended option for you.
A required answer target is never inferred from the round current when the comment is processed.
Each agent has its own current round: a Reviewer's round never replaces a Developer's, and each stays answerable.

The Issue-only `omnigrex:waiting-for-input` label distinguishes a genuine response wait from active or queued work without changing continuation or authorization.

## Submit a complete or partial answer

Create a new Issue comment with one command on its first nonblank line, then your natural-language answer:

```text
/omnigrex answer R7
1. Preserve the existing API.
2. I cannot decide the retention period yet; what evidence would help?
3. The option "Keep the old API", but only for one release.
```

Repository write, maintain, or admin permission is required; a command by anyone else, or by a bot or GitHub App, is ignored without an acknowledgment.
Opening the Issue alone does not grant decision authority.
Commands are admitted only while the Work Item has an active Attempt; after it completes they are ignored without an acknowledgment.
Answers may include natural agreement, numbered partial answers, qualifications, disagreement, or uncertainty.
The agent interprets the actual context; admission does not keyword-match yes or treat it as blanket approval.
Unanswered or ambiguous questions remain unresolved; acceptance of the command is not agreement with its interpretation.
Conflicting responses retain each author's provenance rather than applying last-answer-wins.
The agent must ask which decision governs before dependent action.

Omnigrex acknowledges acceptance and queueing with a response identifier, for example `A12`.
The acknowledgment is separate from the agent's interpretation and does not authorize implementation.
A rejected command receives feedback explaining invalid syntax, an unknown target, a superseded round, or a lifecycle that cannot accept input.
If a round was superseded, use the short reference in the new question comment.
A delayed answer to an old round cannot accept a revised recommendation.

## Amend accepted content

Editing or deleting an accepted comment does not change its accepted record, which the agent received.
In the conversation, agents see the comment's current text, or none once you deleted it.
Explain a correction naturally in a new admitted answer or `/omnigrex steer` message; you do not need to find the earlier input reference.
The agent records exactly which earlier decisions it changes and asks if that is ambiguous.
For a precise optional amendment, use:

```text
/omnigrex amend A12
Correction to my earlier answer: retain the old API for one release.
```

The original response and author remain in history alongside the amendment and its actor.
An unambiguous correction may resolve a contradiction without another question round.
A question whose text, options, or recommendation changes gets a new identity in the next round; an unchanged question may keep its own.

## Steer without a pending question

```text
/omnigrex steer
The deployment target has changed. Reconsider the compatibility assumptions before continuing.
```

Steering, like an answer or amendment for the agent of the active Stage, is queued only while that Stage can wait for human input, that is, it defines a `needs_human_input` outcome, and only until the agent declares another outcome or ends its Turn.
Otherwise the input is not queued, and the acknowledgment says why: the Stage cannot pause, it already declared its outcome, it is finishing, or no Stage is running right now; send it again once the next Stage starts.
An answer or amendment for an agent that is not running is queued, and the acknowledgment says it is delivered when that agent next runs on the Work Item.
A queued steer reaches the agent at its next safe Turn boundary; it is not an immediate stop command.
Use the existing closing/cancellation procedure when work must stop immediately.

Commands execute only on creation of a new comment on the Work Item Issue.
Ordinary comments, mentions, reactions, edits, deletions, quoted commands, fenced or indented code, and commands on later lines do not execute.
Agents still read every comment on the Issue or on the Change Proposal, also one with a command, as part of the conversation, with your later edit of it, and no longer once you delete it.
Do not combine two commands on the command line.
An ordinary comment is not implicit authorization or recovery.

## What happens while waiting

Expected clarification waiting is not a failure or Human Handoff.
The Runtime Process and disposable execution resources are released while the Agent Participant, Agent Session, Workflow Attempt, and Stage activation budgets remain unchanged.
No `omnigrex:run` is needed and no timeout or inactivity period decides an unanswered question.
An accepted partial answer is enough to continue discussion.
All input pending at next-Turn preparation is delivered together, preserving its content, identity, author, and order, without an artificial collection delay.
Later input waits for another Turn; an active Turn is not automatically interrupted.
Pending input fences successful Stage handoff and the Reviewer's `submit_review` until delivery and explicit agent assessment, but does not undo already-published commits or reviews.
When input for an agent arrives while its Turn runs, the agent yields to it by declaring `needs_human_input`, and continues at once in a new Turn with that input.
An assessment that records material uncertainty also fences handoff and review submission until the agent asks again or assesses the input anew.
An answer or amendment for an agent that is not running is queued and reaches that agent when it next runs on the Work Item.

The agent must reconsider old questions and answers against relevant default-branch and Change Proposal changes.
An earlier answer is not approval of code that was never reviewed.
Closing/cancelling a Work Item fences continuation.
Answers, amendments, and steering cannot reactivate completed work, authorize implementation, or recover a Human Handoff.
For an actual `omnigrex:needs-human` condition, follow [explicit Human Handoff recovery](human-handoffs.md#reactivate-after-resolving-the-cause), which creates a fresh Workflow Attempt and resets its budgets.

### Long discussions and corrected decisions

An explicit amendment can correct an already-interpreted response, including an earlier round's still-relevant decision owned by the same Participant.
The earlier answer and interpretation remain in history; the agent must explicitly record its revised interpretation against the amendment.
Repeated amendments may target the same original response: a new correction makes the affected interpretation stale even when its evidence cited a previous correction.
Competing corrections remain available for disambiguation rather than silently selecting the last answer.
If current repository or Change Proposal evidence removes a question's premise, the agent may explicitly mark it obsolete with an explanation, retaining the earlier answer and interpretation without requiring a human to amend a formerly valid answer.
Obsolescence is not permanent: if current evidence restores the unchanged premise, the agent may explicitly renew the interpretation using delivered, read evidence and an explanation.
The obsolete entry has no governing human decision to amend; the renewed decision becomes effective on the same question identity, including in replacement rounds, while all earlier interpretations remain history.
Unchanged questions carried into a replacement round retain their effective accepted evidence; unanswered or amended-but-not-reinterpreted questions remain unresolved.
Materially revised questions use new identities and need new interpretation rather than inheriting approval.

Long discussions remain durable but are not copied in full into every prompt.
The agent's prompt states how many inputs were delivered to the Turn and which rounds they answer, with `get_collaboration_record` available for lossless, ordered retrieval in bounded chunks.
All input pending at preparation remains available in that Turn without a batching delay; later input still belongs to the next Turn.
Successful handoff remains fenced until every delivered record and chunk has been retrieved through the scoped capability.
Skipped, partial, or failed retrieval cannot acknowledge delivery; unread input survives an interrupted Turn and is included in the retained Session's continuation.


### Explicit consideration and historical conflicts

Every delivered input receives a durable explicit agent assessment: changed understanding, an explanation of no change, or unresolved uncertainty.
A short receipt is not that assessment.
A correction can affect several earlier decisions; unaffected decisions and exact accepted source contents remain intact.
Material conflicts remain blocking even when their decisions are absent from the current question round.
When authorized humans disagree, the agent preserves both accounts and asks them to reconcile instead of choosing by recency or preference.
Clear self-revision or explicit acceptance of someone else's proposal can resolve the conflict.
GitHub source links can change or disappear; exact contents, authors and provenance remain in immutable collaboration history rather than depending on those links.
