---
status: accepted
date: 2026-11-01
decision-makers: [Omnigrex Developer]
---
# Serialize Work Item clarification at Turn boundaries

## Context

[Work Item 163](https://github.com/jozala/omnigrex/issues/163) requires normal clarification without changing Workflow Attempt identity, Session ownership, or retry/review budgets.
Question publication and human replies can race with each other, Turn settlement, and successful Stage handoff.
GitHub is the initial interface, not the domain identity or the Agent Session control gateway.

## Decision

Keep transport-independent rounds, individual questions, immutable accepted input, explicit interpretations, and source-correlated receipts in a focused collaboration aggregate.
Persist that aggregate under the Workflow row lock, the same serialization boundary used for preparation and settlement.
Store the aggregate as versioned-migration-owned JSON rather than exposing a generic messaging API or deriving state from mutable Issue comments.
Domain round and response identities are independent of GitHub artifact identities, which remain source metadata.

Reserve a round before publication and admit explicitly addressed answers even before publication confirmation.
Only a verified publication supports expected clarification waiting; an uncertain effect uses the existing operation-marked mutation reconciliation path.
Expected waiting is a successful Turn settlement in the same Stage, with no autonomous successor until input is available.
Preparation freezes an ordered input batch, and subsequent input fences successful handoff until another safe Turn boundary.
The orchestrator alone allocates continuation of the retained Session.

## Rationale

Using Human Handoff for ordinary questions would require explicit reactivation and reset Attempt budgets.
Prompting a running Session directly would violate [ADR 0003](../adr/0003-orchestrator-owns-session-control.md).
Inferring answers from arbitrary comments or consulting edited source comments would make provenance and replay unsafe.
A separate transport-owned queue would introduce another ordering authority competing with Stage settlement.

## Consequences

Collaboration operations must preserve earlier records and validate current lifecycle and responsibility under the Workflow lock.
Adapters verify actor authorization and source identity; they cannot independently prompt a Session or authorize implementation.
The JSON aggregate favors a small, auditable application boundary over independently queryable normalized message tables; future indexing or retention changes require an explicit migration and preservation of accepted history.
Accepted does not establish release qualification; delivery and verification remain part of Work Item 163.

## Amendment (2026-12-23)
Milestone M8 gives a question optional options and a recommended one (UI-Q9, [M8 plan, section 2.9](../plans/m8-native-work-items.md#29-structured-questions)), and the implementation settled what the design left open.
A question has at most 20 options; an option's ID follows the rules of a question's ID, and its label is one line of at most 200 characters.
A label needs a visible character, and two options of a question whose labels differ in no more than surrounding spaces are rejected as duplicates like two with one ID, because people and agents see only the label of a chosen option.
The bounds of options are in the prose of the tool's schema and not in its constraints, so that a violation returns the rejection that names the question instead of a masked schema error.
The options and the recommendation belong to the content of a question identity like the body, because an answer may agree with the recommendation; another recommendation needs another question ID.
An accepted answer holds either one text for the round or the answers to single questions, with each chosen option by its ID.
Omnigrex renders the latter for agents when they read it, with every label and text quoted, in the order of the round, and names the questions left open; it never answers one, also not with the recommendation.
The Turn's prompt names the answered questions and the open ones too, and says that the answer does not settle an open one unless what the person wrote does.
Of an amendment, it names the input that is amended and the questions that the answer at the start of the amendments left open, and no question as answered.
It quotes the IDs of the questions, because an agent chooses them and may do so by a text that it read.
Omnigrex still accepts such an answer as evidence for a question that it left open, because a resolution is the agent's own recorded interpretation with an explanation, as for one text, and a note on one question may settle another.
People give answers to single questions in Omnigrex, as one submission with one idempotency key ([decision 0108](0108-trigger-stages-by-hand-through-omnigrex-action.md)); an answer on GitHub stays one text for the round.
Two people who answer the same round both count, each as the author of an answer, and the agent settles what they answered differently.
An answer to a single question without an option and a text is refused instead of taken as open, so an incomplete submission never passes for a decision to leave a question open.
An amendment is free text whatever it amends: agents see the unchanged answer with its options and the amendment as an input of its own.
On GitHub, a question's body stays Markdown, and its options are a list of their own under the line "Options:", because GitHub would add them to a list at the end of the body otherwise.
A label stands there in a code span, so it shows exactly as written and forms no link, mention, or checkbox, and the recommended option carries the word in bold after the code span, which no label can imitate.
A round with an Omnigrex marker in a label is refused before it is recorded, like one with a marker in a question.
The comment that mirrors answers to single questions names each question by its number in the comment with the round, because that comment does not show the IDs, and shows a chosen option by its label in a code span.
A credential of the Turn in the ID of a question, in the ID that it replaces, or in the label or the ID of an option refuses the round like one in the text of the question ([decision 0106](0106-own-work-items-in-omnigrex.md)).

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
Omnigrex 2.0 keeps the collaboration aggregate, its rounds and reservations, the frozen input batch, and the input fence.
It replaces two clauses.
Instead of persisting the aggregate under the Workflow row lock, Omnigrex locks the Work Item's collaboration row, and the Work Item with it where admission reads the Work Item's state; the legacy Workflow table is gone ([decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md)).
Instead of expected waiting as a successful Turn settlement in the same Stage, a Turn waits by declaring its Stage's `needs_human_input` outcome, which ends the Turn but keeps the activation waiting, and admitted human input continues the activation in the same Session ([decision 0076](0076-continue-waiting-activations-in-the-same-session.md)).
