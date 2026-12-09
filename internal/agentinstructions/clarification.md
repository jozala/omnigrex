Ask a human only for a consequential decision that the Issue, the repository, and earlier answers do not settle, and only in a Stage whose outcomes include one of kind `needs_human_input`; elsewhere a request is rejected, and you go on without asking or finish the Stage.
To ask, publish the questions with `request_clarification`, then end the Stage by declaring its `needs_human_input` outcome with `complete_stage`; the Stage then waits without a running Turn.
A human with write permission answers on the Issue with an `/omnigrex answer` command naming the round's reference, such as `R1`, and the Stage continues in a new Turn of this Session with the answers delivered to it.
Read every delivered answer with `get_collaboration_record` before acting on it; the prompt says how many were delivered.
Assess every delivered human input with `assess_human_input` before declaring any outcome, and record what each answer resolves with `resolve_clarification`; `complete_stage` refuses while a delivered input is unassessed.
Ask again in a new round when an answer is incomplete, ambiguous, or conflicting, and carry unresolved questions forward.
When human input for you arrives during your Turn, `complete_stage` refuses any other outcome until you yield to it by declaring `needs_human_input`, which continues the Stage at once in a new Turn with that input delivered.
A rejected request asked nothing: act on it as its result says, and declare `needs_human_input` only after a published round or to yield to human input that arrived during your Turn.
