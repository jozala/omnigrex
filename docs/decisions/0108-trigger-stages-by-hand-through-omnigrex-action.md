---
status: Accepted; amends 0021, 0079, 0087, and 0091; later changes noted in the record
date: 2026-12-23
decision-makers: [Mariusz]
---
# Trigger Stages by hand through one `omnigrex_action`

## Context
A Workflow Definition lets people start a Stage through `github_command` or `github_label`, which only GitHub can raise.
Whatever a person can do on GitHub should also be possible in the Omnigrex UI, without declaring it twice.

## Decision
`omnigrex_action: <name>` is the core trigger for a Human Action that a Definition declares, with a description, optional input, and `reactivates`.
The UI shows it as a button, and `/omnigrex <name>` runs it on GitHub.
`github_command` is removed, and `github_label` stays as a trigger that only GitHub raises.
Start, comment, answer, amend, steer, resume, close, reopen, and editing exist on every Work Item without a declaration.
The core answers which actions are admissible now, by the same rules that admit them.
A repeated action returns the first result.
GitHub events keep checking repository roles, and actions from the UI do not.
`started_by: human` replaces `github_label` there.

## Amendment (2026-12-23)
The implementation settled what the decision left open:
An action takes neither `on` nor `actor`: its command counts on the Linked Issue and on the Work Item's Change Proposal, and on GitHub it needs write permission.
At most one trigger of a Workflow declares an action, and its description is one line of at most 300 characters.
A Stage that requires the `change_proposal` input, or evaluates the checks of the Change Proposal, gets the Work Item's current Change Proposal; without an open one the action is inadmissible, also when the Stage's Role could open one.
An action whose Stage used up its budget is admissible, and running it goes to the Stage of `on_limit_exhausted` or to Human Handoff, as the trigger always did.
The query tells beforehand which of the two happens and which Stage that stops, and the UI shows it beside the button, which stays enabled (2026-12-25).
It also tells when the Stage is queued, so that the end or a Human Handoff of the Attempt before its turn drops it, and a new commit, too, when it is queued for one; the core stays as it is, and the timeline tells what did not start (2026-12-25).
Once the Change Proposal was merged, nothing that a person does starts an agent, also in an Attempt that is still active, because its Turn would only hand the Attempt off, nor the checks of the Change Proposal (2026-12-25).
A Stage that does its work without an agent still starts then, such as one that publishes the plan or one that takes the merge in; when a budget is used up, the Stage of `on_limit_exhausted` decides (2026-12-25).
Every answer, amendment, and steering is refused after the merge, in Omnigrex and on GitHub, also while an agent runs: only its next Turn would read it, which does not start, and the agent would lose the outcome that it can still declare (2026-12-25).
A text given to an action with `input: none` is not its input, and the entry of the action keeps it.
A command on the Linked Issue counts from the moment that the Work Item exists, also before its first agent Turn.
An action without its required text is refused, and a command on GitHub that lacks it is answered with a comment.
The query calls such an action admissible, because only the text is missing.
The entry that an accepted action leaves in the conversation holds its idempotency key and who acted, so a repeated key returns the first result for as long as the Work Item exists.
After somebody ran an action by a command on GitHub, a click on the same action in Omnigrex runs it again, also on a page that still shows the Work Item as it was before, because the entry of a command holds the ID of its delivery and not the key of the action (accepted, UI-Q42).
A key has at most 200 bytes, and a key or a person that a store cannot hold is an error of the caller instead of a refusal, and so is a person whose name or external ID has a line break or another control character.
An action or input that is refused in Omnigrex leaves no trace and keeps its key free, while the refusal of a command on GitHub is a comment and an entry of the conversation, as every refusal there.
A message, an answer, an amendment, and a steering have a key per submission, which the query does not give.
The note of a resume is a message of its own, saved together with the resume.
The first agent Turn after the resume gets it with the rest that humans wrote since the Human Handoff, also when the resumed Stage runs no agent or the Work Item is handed off again before that Turn.
The text that a person gave an action in Omnigrex is part of that rest, as the comment of a command is, and an action without a text is not.
A Turn that the runtime accepted and that failed before its agent read the prompt counts as that Turn, and the note stays readable in the conversation (accepted, UI-Q42).
When the runtime accepted a Turn but its answer to Omnigrex was lost, and the work was handed off before the agent declared an outcome, the next Turn gets the note again and may hear that its Agent Session is new (accepted, UI-Q42).
An event on a pull request finds its Work Item by the recorded Change Proposal, and by the marker in the pull request's description only while none is recorded, so replacing the description does not stop commands and labels.
When Omnigrex stops after it accepted an answer, an amendment, or a steering and before it recorded the entry, the agent still gets the input, and the conversation shows it only once the same submission is repeated (accepted, UI-Q42).
Omnigrex refuses an amendment that no agent would read, because its Attempt ended or its agent never runs again, while on GitHub the same amendment is accepted and recorded, and for an ended Attempt as retired, except after the merge (2026-12-25).

## Amendment (2026-12-25)
The query also gives close and reopen, for a Work Item that nobody started, too.
Their key counts how often people closed and reopened the Work Item in Omnigrex, so everyone who sees the same state has the same key, and each closing after a reopening has a new one.
After the Linked Issue was closed and reopened on GitHub, a page from before still closes the Work Item, because it shows it open, as it is.
In Omnigrex a refusal names no command and no label, since a button does the same there; the replies on GitHub still do.
A submission in the UI that has a key of its own keeps it while its content is the same and Omnigrex did not accept it, so a repetition acts once also when an answer was lost, and changed content is another submission.
The answer to a repeated key says whether the same person or somebody else acted before, which the core tells by who they are at the authentication proxy, since two people may have one name.
The key of an action comes from the query, so a text that was changed after a lost answer has the same key; when the earlier try was accepted, the page says so and keeps the changed text.
The page takes a note of a resume only in Human Handoff, since after a resume from another state only a Stage that takes the `work_item` input would get it.

## Rationale
Letting people emit any `omnigrex_event` was rejected: it could skip a gate, for example by emitting the event of passed checks, and an event has no description to show.
A button that starts any Stage was rejected for now, because it also skips gates and nobody has needed it yet.
Deriving buttons from `github_label` triggers would keep GitHub's terms in the UI.

## Consequences
This amends [decision 0079](0079-activate-stages-only-through-explicit-triggers.md) with a new explicit trigger, and Stages still start only through triggers.
It replaces the `github_command` that decisions [0021](0021-activate-from-current-change-proposal.md) and [0091](0091-complete-stage-inputs-and-the-resume-context.md) name.
It extends the rule of decision 0087 that `omnigrex_event` is the only core trigger.
Whoever passes the authentication proxy can act without a role on GitHub.

## Links
- [M8 plan, section 2.4](../plans/m8-native-work-items.md#24-human-actions), UI-Q10 to Q12, Q38, Q40, and Q42
