Ask a human only for a consequential decision that the Issue, the repository, and earlier answers do not settle.
To ask, publish the questions with `request_clarification`, then end the Stage by declaring its `needs_human_input` outcome with `complete_stage`; the Stage then waits without a running Turn.
A human with write permission answers on the Issue with an `/omnigrex answer` command naming the round's reference, such as `R1`, and the Stage continues in a new Turn of this Session with the answers delivered to it.
Read every delivered answer with `get_collaboration_record` before acting on it; the prompt says how many were delivered.
Assess every delivered human input with `assess_human_input` before declaring any outcome, and record what each answer resolves with `resolve_clarification`; `complete_stage` refuses while a delivered input is unassessed.
Ask again in a new round when an answer is incomplete, ambiguous, or conflicting, and carry unresolved questions forward.
A rejected request asked nothing: repair it as its result says, and never declare `needs_human_input` without a published round.
