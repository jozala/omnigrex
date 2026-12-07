# Legacy baseline divergence map

The goldens in this directory record the legacy coordinator on the baseline scenarios of package `internal/scenario/baseline`.
The configurable coordinator replays the same scenarios and must match each golden except for the difference classes listed here.
Each entry says what differs, why the difference is acceptable or expected, and which scenarios it affects.
An entry covers a class of transcript lines, not single lines, and a difference outside every entry is a parity failure.

## 1. Binding label

The legacy coordinator starts work when a human adds `omnigrex:run` to the Issue, and the Developer App removes that label when the Workflow leaves its start state.
The configurable coordinator starts a Workflow when a human adds its binding label `omnigrex:workflow:<name>`.
The difference is expected, because the label is part of each coordinator's `baseline.Setup` and the scenarios themselves never name it.
It affects the human label mutation and the label's later removal in every scenario.

## 2. Comment text

Transcripts project comments by marker class only (`omnigrex` or `unmarked`) and never by their text.
The wording of summaries, review progress comments, Human Handoff comments, and acknowledgements therefore differs freely between coordinators.
This is acceptable, because comment text is presentation that the plan lets each Definition configure, while the comment's author, target, and class stay compared.
It affects every scenario with an Omnigrex comment, which is every baseline scenario.

## 3. `omnigrex:run` actor-check gap

The legacy coordinator accepts `omnigrex:run` from any actor and does not check the actor's repository permission.
The configurable coordinator applies the default write-or-above actor policy to every trigger.
This is an intended fix, and no baseline transcript shows it, because every baseline human has write permission.
It affects the label additions of every scenario only in principle, and new scenarios such as `binding-by-read-only-actor-ignored` cover the fixed behavior.

## 4. Stage names

Legacy admissions report the legacy Stage IDs `implementation` and `review`, and a Developer Turn that repairs CI or addresses requested changes is also `implementation`.
The configurable coordinator reports the Stage names of its Definition, such as `development`, `ci_fix`, `review`, and `review_fix` in the legacy-equivalent template.
This is expected, because Stage names come from the Definition, while the Profile, Role, and input digest of each admission stay compared.
It affects the admissions of every scenario.

## 5. `omnigrex:run` as both start and resume label

The legacy `baseline.Setup` uses `omnigrex:run` as both the start label and the resume label, so resuming after a Human Handoff looks like starting again, again without an actor check.
The configurable coordinator starts with the binding label and resumes the interrupted activation with `omnigrex:run` under the trigger's actor policy.
This is expected, because the resume label is part of the Setup and the resumed work, its admission, and its effects stay compared.
It affects `handoff-and-resume`.

## 6. State labels on the Change Proposal

The legacy coordinator projects its Workflow state label (`omnigrex:developing`, `omnigrex:reviewing`, `omnigrex:pr-ready`, or `omnigrex:needs-human`) on the Change Proposal as well as on the Issue.
The configurable coordinator applies an optional Stage status label and the label actions its Definition configures, which need not target the Change Proposal.
This is acceptable, because state presentation is configurable (plan section 3.11), and the template decides in F2 which labels it mirrors.
It affects every scenario that opens a Change Proposal, which is every scenario except `blocked-outcome-handoff`, `infra-retry-limit`, and `non-user-comment-not-an-answer`.

## 7. Wait labels and edited progress comments

The legacy coordinator shows a CI wait with `omnigrex:waiting-for-ci` on the Issue and the Change Proposal and with one review progress comment on each, which it edits with a PATCH on every change of the wait.
It shows a clarification wait with `omnigrex:waiting-for-input` on the Issue.
The configurable coordinator presents waits through its CI Stage, its clarification adapter, and its configured actions, which may label, comment, or edit differently.
This is acceptable, because wait presentation is configurable, while the wait itself shows in the admissions, which stay compared.
It affects every scenario that waits for CI, which is every scenario with a Change Proposal, and `clarification-round-trip` and `non-user-comment-not-an-answer` for the input wait.

## 8. Assessing human input before handing off

The legacy Developer must call `assess_human_input` for every delivered answer and `resolve_clarification` for every question of its round before the legacy terminal tools accept its outcome.
The scenarios express this as the portable `AssessInput` intent, which the legacy binding maps to those two tools and the configurable binding maps to whatever its tools require.
This is acceptable, because tool calls are not part of the transcript, and the admission of the answering Turn, with the answer in its input digest, stays compared.
It affects `clarification-round-trip`.

## 9. No separate CI Stage

The legacy coordinator waits for CI inside its review Stage through review admission, and a failed CI returns the Change Proposal to an `implementation` Turn.
The configurable coordinator gates review with a non-agent `ci` Stage and repairs in a `ci_fix` Stage, as in the legacy-equivalent template.
This is expected, because a non-agent Stage admits no Turn, so admissions stay comparable apart from the Stage names of entry 4.
It affects `ci-pass-then-review`, `ci-fail-repair-limit`, `ci-timeout`, and every scenario that passes CI before a review.

## 10. Change Proposal left open on closure

When the Issue is closed, the legacy coordinator stops the Workflow and removes its state labels, but leaves the Change Proposal open.
The configurable coordinator may close the Change Proposal or leave it open, as its `on_cancel` actions configure.
This is acceptable, because closing a Change Proposal is a configurable action, while the stopped work shows in the admissions.
It affects `closure-mid-activity`.

## 11. A live Turn finishes after closure

The legacy coordinator does not interrupt the live Turn when the Issue is closed: the Turn still hands off, posts its summary comment, and its review state labels, CI wait label, and progress comments appear before the closure removes them.
The configurable coordinator stops active work when the Issue closes, so the late summary comment and the transient labels may be missing.
This is acceptable, because the final state is the same: the Issue is closed, no state label remains, and no review Turn is admitted.
It affects `closure-mid-activity`.

## 12. Comment wording, count, and placement

Besides the text of entry 2, the legacy coordinator decides which comments exist: a summary comment on the Change Proposal for each handoff to review, a progress comment on the Issue and the Change Proposal for each CI wait, a Human Handoff comment on the Issue and on the Change Proposal when there is one, the clarification question on the Issue, and an acknowledgement of each human answer on the Issue.
The configurable coordinator posts the comments its Definition's actions configure, so their number and their targets may differ.
This is acceptable, because comments are one-off effects owned by hooks (plan section 3.11), and the template reproduces them where F2 decides to.
It affects every scenario.

## 13. Repository label provisioning

The legacy Developer App creates its state labels in the repository on the first label reconcile of a Workflow, and creates `omnigrex:waiting-for-ci` and `omnigrex:waiting-for-input` when a wait first needs them.
The configurable coordinator creates only the labels its Definition and GitHub settings name, at the time its adapters choose.
This is acceptable, because repository label creation is presentation and changes no Work Item.
It affects every scenario.

## 14. Repeated PR-ready label reapplication

Each legacy label reconcile in the PR-ready state first removes every state label and then adds `omnigrex:pr-ready` again, so each queued reconcile shows a removal and a re-addition of the same label on the Issue and the Change Proposal.
The configurable coordinator projects labels level-based and need not reapply an unchanged label.
This is acceptable, because the final labels are the same, and the extra pairs are redundant writes rather than behavior.
It affects `review-approve`, `changes-requested-loop`, `ci-pass-then-review`, and `stale-review-on-push`.

## 15. Infrastructure retry count

The legacy coordinator retries a crashed Runtime Process once and then hands the Work Item to a human, so `infra-retry-limit` shows two admissions of the same Developer Turn inputs.
The configurable coordinator retries under a deployment-owned infrastructure retry limit, which may allow a different number of attempts.
This is acceptable when the deployment configures the legacy limit, and the Human Handoff and its presentation stay compared.
It affects `infra-retry-limit`.
