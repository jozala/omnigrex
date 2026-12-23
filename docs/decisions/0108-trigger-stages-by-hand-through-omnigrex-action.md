---
status: accepted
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

## Rationale
Letting people emit any `omnigrex_event` was rejected: it could skip a gate, for example by emitting the event of passed checks, and an event has no description to show.
A button that starts any Stage was rejected for now, because it also skips gates and nobody has needed it yet.
Deriving buttons from `github_label` triggers would keep GitHub's terms in the UI.

## Consequences
This amends [decision 0079](0079-activate-stages-only-through-explicit-triggers.md) with a new explicit trigger, and Stages still start only through triggers.
It extends the rule of decision 0087 that `omnigrex_event` is the only core trigger.
Whoever passes the authentication proxy can act without a role on GitHub.

## Links
- [M8 plan, section 2.4](../plans/m8-native-work-items.md#24-human-actions), UI-Q10 to Q12, Q38, and Q40
