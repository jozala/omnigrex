# How the milestone templates work

[Repository-owner guide](README.md) · [Deliver a milestone](deliver-a-milestone.md)

## The milestone template

| Stage | Runs | Starts when | Budget per Attempt |
| --- | --- | --- | --- |
| `design` | `planner` | The Attempt starts, or a human runs `redesign` | 10 |
| `publish_plan` | A [publish Stage](../reference/publish-stage.md) with `merge` | A human runs `dispatch`, also on a completed milestone, or acceptance finds gaps | None |
| `dispatch` | `dispatcher` | The plan is published, or a slice finished, asks, stopped, or was closed | 200 |
| `main_checks` | A [CI gate on the default branch](../reference/ci-gate.md#checks-on-the-default-branch) with `checks: all` and a 4h deadline | The Dispatcher declares every slice resolved | None |
| `acceptance` | `planner` | `main_checks` passed, failed, or timed out | 3 |
| `publish_final` | A publish Stage with `merge` | Acceptance accepted the delivery | None |

`design`'s `designed` outcome replaces the description with the plan and comments how to go on; it emits no event, so the milestone is idle until a human runs an action.
The `dispatch` budget lets each slice wake the Dispatcher a few times, and the `slice` Definition's `started_by` admits at most 40 slices per milestone, across all its Attempts.
`acceptance` runs at most three times per Attempt: when the third also finds gaps, its follow-up slices still run, and the next `main_checks` result moves the milestone to Human Handoff instead of starting a fourth acceptance.

### What the Dispatcher does

Each time it wakes, the Dispatcher reads the plan with `get_plan` and the state of its slices with `list_work_items`; the event that woke it only says why.
Events replace each other while it is busy, such as while it waits for your answer or while `main_checks` runs, so it acts on that state, never on the event alone.
It counts a slice as resolved when its Change Proposal merged or a human closed it, and starts only the slices that can start now: not started yet, with every slice they depend on merged, in the plan's order, which is their priority.
It records each slice's dependencies with `depends_on`, which Omnigrex shows but does not enforce.
Its Profile keeps at most 4 slices in flight, slices started and not resolved; Omnigrex does not enforce that limit either.
Before it starts a slice that depends on a slice that a human closed, it asks the milestone's author and waits for the answer.

When a slice asks a question or stops in a Human Handoff, the slice sends `slice.asks` or `slice.stopped`, which wakes the Dispatcher.
When the milestone itself stops in a Human Handoff, its slices go on with their own work, and their events wake no Dispatcher until you resume the milestone.
On every wake it relays each slice that waits for an answer, stopped in a Human Handoff, or sits idle until a human runs an action, with the slice's key, Work Item, and title, such as S3 W-12 "Add the greeting file", by which you find it on Home, or its Issue among the sub-issues of the milestone Issue, its state, the Stage, and a mention of the milestone's author.
It skips a slice that an earlier relay already covered with the same state and the same `state_since`, the time that `list_work_items` reports for the state, so a slice that asks or stops a second time is relayed again.
It cannot read the slice's description or conversation, so it quotes a slice's question or stop only when that slice's own event woke it; otherwise you read the details on the slice's page or Issue.
When the same wake asks you a question of its own, the relays go into that question.
It never answers a slice's question or resumes a slice: you do that on the slice's page or Issue.
It declares `dispatched` when it started a slice or relayed a question, a stop, or a wait, which writes its short status update into the milestone's conversation and on its Issue, if it has one, and `waiting` otherwise, which writes none.
When every slice is resolved and the plan has no slice left to start, it declares `all_resolved`, which comments that the milestone waits for the checks and starts `main_checks`.
It declares it once per round, that is once after it last started a slice or read a new plan revision: a merge also closes the slice, which wakes the Dispatcher a second time, and its Profile then has it declare `waiting`, so the checks and the acceptance run once.

### How acceptance works

`main_checks` waits for every check suite, check run, and commit status on the default branch's head, as it was when `main_checks` started, for up to 4 hours, so the deployment checks that run only after a merge count too; see [`checks: all`](../reference/ci-gate.md#checks-on-the-default-branch) for Apps whose check suites never complete.
Whatever it decides, `passed`, `failed`, or `timed_out`, it starts `acceptance`, whose prompt names the failing or unfinished checks.
`acceptance` runs the `planner` Profile, so it continues the design Agent Session that holds your answers.
It checks the default branch against the approved record of the published plan clause by clause and relies on CI on the default branch for the gates, heavy ones included; no human qualification step follows.
A clause that the milestone's author changed in the milestone's conversation, other than by asking for a redesign, is judged as changed, and one that the author dropped there is no gap.

- `accepted` is a plan revision whose status says delivered and accepted, with the evidence for each clause and the decisions of the approved record that no slice implemented; `publish_final` publishes it to the same file and merges it, which completes the milestone.
- `gaps_found` is a plan revision with a remaining-work section; `publish_plan` publishes it and wakes the Dispatcher, which starts the follow-up slices, and those slices pin the revision with the remaining work.

### A redesign around the acceptance

What you write to ask for a redesign, and the redesign itself, count only once you dispatched it.
When the acceptance comes first, it judges the published plan, and its own revision names the redesign in one line as not approved.
Dispatching then publishes the acceptance's revision and not the redesign, so to take the redesign up, run `design` again, which reads it: run `redesign`, or resume the milestone once it is completed.
Then dispatch the new plan.

Do not run `redesign` while `acceptance` runs, that is from the end of `main_checks` until the acceptance's plan is published.
The redesign would wait for the acceptance and then run before the publish Stage, which publishes the latest revision, so your redesign would reach the default branch without your approval.

## The slice template

| Stage | Runs | Starts when | Budget per Attempt |
| --- | --- | --- | --- |
| `planning` | `planner` | The Attempt starts | 1 |
| `atdd` | `atdd` | The slice plan is published | 1 |
| `development` | `developer` | ATDD opened the Change Proposal | 1 |
| `ci` | A CI gate on the Change Proposal | Development or a fix published, or a human runs [`check`](../users/human-handoffs.md#check-ci-after-a-human-repair), also from Human Handoff or after completion | None |
| `ci_fix` | `developer` | CI failed | 3 |
| `integrity_review` | `integrity-reviewer` | CI passed | 6 |
| `correctness_review` | `correctness-reviewer` | The integrity review approved | 6 |
| `review_fix` | `developer` | A review requested changes | 3 |
| `merge` | A [merge Stage](../reference/merge-stage.md), `squash` | The correctness review approved | None |
| `resolve_conflict` | `developer` | The merge found a conflict, or a head behind a branch that requires up-to-date branches | 2 |

- `planning` reads the slice's description and conversation and, with `get_plan` at level 1, the milestone plan, and writes a slice plan that names the decisions the slice implements; the plan is posted on the slice's page and Issue and continues directly into `atdd`.
- `atdd` writes the acceptance tests, verifies locally that they fail for the right reason, commits them alone, and opens the Change Proposal; its outcome posts the ATDD commit and the failing output on the slice's page and Issue.
  No CI run proves the tests red by default.
- `development` implements on that Change Proposal without changing the ATDD commit's tests, writes the decision records that the slice plan names, and documents user-facing changes.
- `integrity_review` diffs the tests against the ATDD commit; `correctness_review` checks the slice against the approved record, its decision records, and the documentation of its user-facing changes.
  There is no separate documentation review Stage by default.
- `merge` merges the head that the correctness Reviewer approved and deletes the branch; `merged` ends the Attempt and sends `slice.finished` to the milestone.
- `resolve_conflict` continues the implementing Developer's Agent Session, merges the base branch in, resolves the conflicts, and publishes, so CI and both reviews run again before the merge.
- Every `needs_human_input` outcome sends `slice.asks` to the milestone, and `on_handoff` sends `slice.stopped`; Omnigrex itself sends `work_item.closed` when the slice is closed, by a person or after its merge.

A slice that a human binds with `omnigrex:workflow:slice` runs the same way without a milestone; its events are recorded and start nothing.
