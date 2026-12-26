# Legacy baseline divergence map

The goldens in this directory record the legacy coordinator on the baseline scenarios of package `internal/scenario/baseline`.
The configurable coordinator replays the same scenarios and must match each golden except for the difference classes listed here.
Each entry says what differs, why the difference is acceptable or expected, and which scenarios it affects.
An entry covers a class of transcript lines, not single lines, and a difference outside every entry is a parity failure.
The entries mirror `baseline.Divergences` in order, one heading per Divergence ID.
A mechanical entry has a `Normalize` function there, and `baseline.Normalize` applies them all to both transcripts before comparison.

## 1. Binding label

The legacy coordinator starts work when a human adds `omnigrex:run` to the Issue, and the Developer App removes that label when the Workflow leaves its start state.
The configurable coordinator starts a Workflow when a human adds its binding label `omnigrex:workflow:<name>`.
The difference is expected, because the label is part of each coordinator's `baseline.Setup` and the scenarios themselves never name it.
It affects the human label mutation and the label's later removal in every scenario.

## 2. Comment text

Transcripts project comments by marker class only (`omnigrex` or `unmarked`) and never by their text.
The wording of summaries, review progress comments, Human Handoff comments, and acknowledgements therefore differs freely between coordinators.
This is acceptable, because comment text is presentation that the plan lets each Definition configure, while the comment's author, target, and class stay compared.
It affects every scenario with an Omnigrex comment, which is every baseline scenario except `closure-mid-activity`, whose stopped Turn posts none.

## 3. `omnigrex:run` actor-check gap

The legacy coordinator accepts `omnigrex:run` from any actor and does not check the actor's repository permission.
The configurable coordinator applies the default write-or-above actor policy to every trigger.
This is an intended fix, and no baseline transcript shows it, because every baseline human has write permission.
It affects the label additions of every scenario only in principle, and new scenarios such as `binding-by-read-only-actor-ignored` cover the fixed behavior.

## 4. Stage names

Legacy admissions report the legacy Stage IDs `implementation` and `review`, and a Developer Turn that repairs CI or addresses requested changes is also `implementation`.
The configurable coordinator reports the Stage names of its Definition, such as `development`, `ci_fix`, `review`, and `review_fix` in the legacy-equivalent template.
This is expected, because Stage names come from the Definition, while the Profile, Role, and rendered inputs of each admission stay compared.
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
`closure-mid-activity` is the exception among them: it opens a Change Proposal, but the closure stops the Turn before its hand-off, so no state label ever reaches the Change Proposal.
This entry also waives the order, and only the order, of Omnigrex label mutations relative to each other and to Omnigrex comments: of state labels and wait labels alike, on the Issue as well as on the Change Proposal.
The order of comments relative to each other is not waived.
It covers order between independent legacy workers, such as the label worker's changes before the Human Handoff comment worker's comments, and order within one reconcile, such as its additions before its removals.
That order follows the scenario target's worker list, which production does not guarantee.
The existence of every label change and every comment is not waived by this sentence: the label changes, the comments, and the final labels stay compared under their own entries, and only their interleaving does not.

## 7. Wait labels and edited progress comments

The legacy coordinator shows a CI wait with `omnigrex:waiting-for-ci` on the Issue and the Change Proposal and with one review progress comment on each, which it edits with a PATCH on every change of the wait.
It shows a clarification wait with `omnigrex:waiting-for-input` on the Issue.
The configurable coordinator presents waits through its CI Stage, its clarification adapter, and its configured actions, which may label, comment, or edit differently.
This is acceptable, because wait presentation is configurable, while the wait itself shows in the admissions, which stay compared.
Its normalizer drops every edit of an Omnigrex comment (`PATCH .../issues/comments` of class `omnigrex`) and keeps edits of other comments, and the wait labels remain covered by this entry.
It affects every scenario that waits for CI, which is every scenario with a Change Proposal except `closure-mid-activity`, whose Turn the closure stops before any CI wait, and `clarification-round-trip` and `non-user-comment-not-an-answer` for the input wait.

## 8. Assessing human input before handing off

The legacy Developer must call `assess_human_input` for every delivered answer and `resolve_clarification` for every question of its round before the legacy terminal tools accept its outcome.
The scenarios express this as the portable `AssessInput` intent, which the legacy binding maps to those two tools and the configurable binding maps to whatever its tools require.
This is acceptable, because tool calls are not part of the transcript, and the admission of the answering Turn, with the answer among its inputs, stays compared.
It affects `clarification-round-trip`.

## 9. No separate CI Stage

The legacy coordinator waits for CI inside its review Stage through review admission, and a failed CI returns the Change Proposal to an `implementation` Turn.
The configurable coordinator gates review with a non-agent `ci` Stage and repairs in a `ci_fix` Stage, as in the legacy-equivalent template.
This is expected, because a non-agent Stage admits no Turn, so admissions stay comparable apart from the Stage names of entry 4.
Waiting inside its review Stage, the legacy coordinator shows `omnigrex:reviewing` on the Issue from the Developer's handoff on, beside `omnigrex:waiting-for-ci`, and removes both when CI fails or times out.
The configurable coordinator shows the review Stage's status label only once the `ci` Stage passed, so the legacy review label's addition belongs at the end of the CI wait, and a review label that only covered a failed or timed-out wait does not exist.
The CI wait itself, its wait label on the Issue, and the order of the check runs relative to every other change stay compared.
It affects `ci-pass-then-review`, `ci-fail-repair-limit`, `ci-timeout`, and every scenario that passes CI before a review.

## 10. Change Proposal left open on closure

When the Issue is closed, the legacy coordinator stops the Workflow and removes its state labels, but leaves the Change Proposal open.
The configurable coordinator may close the Change Proposal or leave it open, as its `on_cancel` actions configure.
This is acceptable, because closing a Change Proposal is a configurable action, while the stopped work shows in the admissions.
The legacy closure stops the live Turn before it reaches an outcome, so the golden has no summary comment, review label, or CI wait after the closure, and the configurable coordinator must stop it as early.
It affects `closure-mid-activity`.

## 11. Comment wording, count, and placement

Besides the text of entry 2, the legacy coordinator decides which comments exist: a summary comment on the Change Proposal for each handoff to review, a progress comment on the Issue and the Change Proposal for each CI wait, a Human Handoff comment on the Issue and on the Change Proposal when there is one, the clarification question on the Issue, and an acknowledgement of each human answer on the Issue.
The configurable coordinator posts the comments its Definition's actions configure, so their number and their targets may differ.
This is acceptable, because comments are one-off effects owned by hooks (plan section 3.11), and the template reproduces them where F2 decides to.
The entry does not waive the Human Handoff comment on the Issue: every Human Handoff must still post an Omnigrex comment on the Issue, while its copy on the Change Proposal and the other comments listed here may differ.
It affects every scenario except `closure-mid-activity`, which has no Omnigrex comment.

## 12. Repository label provisioning

The legacy Developer App creates its state labels in the repository on the first label reconcile of a Workflow, and creates `omnigrex:waiting-for-ci` and `omnigrex:waiting-for-input` when a wait first needs them.
The configurable coordinator creates only the labels its Definition and GitHub settings name, at the time its adapters choose.
This is acceptable, because repository label creation is presentation and changes no Work Item.
Its normalizer drops every repository label creation (`POST .../labels`).
It affects every scenario.

## 13. Infrastructure retry count

The legacy coordinator retries a crashed Runtime Process once and then hands the Work Item to a human, so `infra-retry-limit` shows two admissions of the same Developer Turn inputs.
The configurable coordinator retries under a deployment-owned infrastructure retry limit, which may allow a different number of attempts.
This is acceptable when the deployment configures the legacy limit, and the Human Handoff and its presentation stay compared.
It affects `infra-retry-limit`.

## 14. Review-loop budget

The legacy coordinator hands the Work Item to a human on the third changes-requested review, after the Developer addressed two, so `review-limit-exhausted-handoff` shows three review admissions and two fix admissions.
The illustrative template of plan section 4 sets `max_activations_per_attempt: 3` on `review_fix`, which would admit a third fix instead of handing off.
The legacy-equivalent template `.omnigrex/workflows/development.yaml` therefore sets `max_activations_per_attempt: 2` on `review_fix`, so it hands off on the third changes-requested review as the legacy coordinator does.
A Definition with another `review_fix` budget differs from the legacy coordinator here.
This is expected, because the budget is part of each Definition, while the Human Handoff and its admissions stay compared.
It affects `review-limit-exhausted-handoff` and, in principle, `changes-requested-loop`.

## 15. Review as a fix Turn input

A legacy Developer Turn that addresses requested changes does not reference the review as an input, so its admission shows only the Issue and the Change Proposal at the reviewed commit.
The configurable coordinator passes the triggering event payload, which is the changes-requested review, as a Stage input of `review_fix` (Q17), with its source activation and Stage provenance (Q18).
This is expected, because Stage inputs come from the Definition's fixed source set, while the Profile, Role, and the Issue and Change Proposal inputs stay compared.
It affects `changes-requested-loop` and `review-limit-exhausted-handoff`.

## 16. CI result as a Turn input

A legacy Developer Turn that repairs CI and a legacy Reviewer Turn admitted after CI do not reference the CI result as an input, so their admissions show only the Issue and the Change Proposal at the evaluated commit.
The configurable coordinator passes the triggering event of the `ci` Stage's outcome as a Stage input of `ci_fix` and `review` (Q17), with its source activation and Stage provenance (Q18): `ci.failed` with the failing checks, bounded and sanitized, and `ci.passed` with the CI result.
This is expected, because Stage inputs come from the Definition's fixed source set, while the Profile, Role, and the Issue and Change Proposal inputs stay compared.
It affects `review-approve`, `ci-pass-then-review`, `ci-fail-repair-limit`, and every scenario that admits a Turn after a CI result.

## 17. CI repair budget per Attempt

The legacy coordinator counts CI repairs per Attempt and resets the count when CI passes after a repair, so a later CI failure may start three more repairs.
The configurable coordinator bounds `ci_fix` with its `max_activations_per_attempt` budget, which counts every activation of the Attempt with an agent-declared outcome and is never reset (Q11).
This is intended, because a budget per Attempt bounds every loop of the Definition without hidden state, while the first three repairs and the Human Handoff after them stay compared.
No baseline transcript shows it, because no baseline scenario passes CI between two CI failures; the scenario `TestTheCIRepairBudgetIsNotResetBySuccess` covers the behavior.

## 18. Change Proposal as a resumed Turn input

A legacy Developer Turn that resumes work after a Human Handoff references the open Change Proposal at its current head as an input, so the resumed admission in `handoff-and-resume` shows the Issue and the Change Proposal.
The configurable coordinator resumes the interrupted activation in a new Attempt with its Stage's inputs from the Definition (Q12, Q17), and the `development` Stage started by `workflow.started` takes only the Issue.
This is expected, because Stage inputs come from the Definition's fixed source set, and the resumed agent finds the Change Proposal through its MCP tools, while the Profile, Role, Stage, and Issue input of the resumed admission stay compared.
It affects `handoff-and-resume`.

## 19. A person's request for changes

The legacy coordinator starts nothing for a review that a person gives, so whoever wants changes also has to start the work again.
The `review_fix` Stage of the legacy-equivalent template has the trigger `review: changes_requested` with `reactivates: [completed]`, so a person's request for changes starts it in the active Attempt, or in a new one after the Attempt completed.
This is intended, because people review mostly once the work completed; removing the trigger restores the legacy behavior.
No baseline transcript shows it, because nobody but the Reviewer gives a review in a baseline scenario; the scenarios of `request_changes_test.go` in package `internal/scenario/configurabletarget` cover the behavior.
