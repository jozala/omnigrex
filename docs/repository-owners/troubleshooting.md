# Troubleshoot repository setup

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

Start with the operator's repository preflight output.
Publish fixes to the authoritative revision, then coordinate preflight; a Work Item in Human Handoff then resumes with `omnigrex:run`.

| Symptom | What to check |
| --- | --- |
| Profile discovery fails | Every direct `.omnigrex/team/*.md` file, strict front matter, unique names, and known Roles |
| Doctor reports an invalid Workflow Definition | The file and reason in the error: an invalid Definition, a Definition without a Stage on `workflow.started`, a Stage naming an Agent Profile that `.omnigrex/team/` does not hold at the same commit, a [state indicator](../reference/repository-configuration.md#state-indicators) that a label action, a trigger, another state, or a Stage status also names, or a [`started_by`](../reference/repository-configuration.md#started-work-items) that is empty, lists a `workflow` entry without `max_per_source`, or names a Workflow that the default branch does not define; validate the Definition against [`omnigrex workflow-schema`](../reference/commands.md#workflow-schema) |
| A binding label is removed with a comment | The comment's reason. Doctor reports the same reason for an invalid repository configuration, since both share its validation: an invalid Workflow Definition, a Definition without a Stage on `workflow.started`, which invalidates every Workflow of the repository, or a Stage naming a missing Agent Profile. Doctor passes when the label names no Workflow of the default branch, the Issue is closed, or the Workflow's [`started_by`](../reference/repository-configuration.md#started-work-items) lists no `github_label`, so only the Workflows it names start it; check the label's Workflow name, the Issue state, and the Workflow's `started_by`, and validate the Definition against [`omnigrex workflow-schema`](../reference/commands.md#workflow-schema) |
| A Started Work Item's Issue carries its binding label but no Workflow runs | The Issue's state and the operator's coordinator log for its key. An Issue closed before Omnigrex bound it stays a closed [Started Work Item](../reference/repository-configuration.md#started-work-items) that starts no work, even after it is reopened: reopen it, then remove its binding label and add it again. The same holds for an Issue that Omnigrex recorded as gone while GitHub could not read it, such as while the repository's Issues were disabled: remove its binding label and add it again. Omnigrex records an Issue as gone only after a second gone answer, read on a later pass of the effect worker, with both answers coming at least the longest a `create_work_item` call can run, plus a margin, after the latest call. Passes run about a minute apart and after consumed Turn results, and a Started Work Item that keeps failing is tried less often, so how long GitHub must keep missing the Issue before Omnigrex records it as gone is approximate, and an Issue that GitHub reads again before then is still bound. A Started Work Item that Omnigrex could not bind yet, such as one whose Workflow the default branch no longer defines, is bound once the default branch defines it again |
| A Source Work Item's Issue lacks the "Omnigrex started #N" comment for a Started Work Item | The operator's coordinator log for its key. A failed comment does not hold back the binding: after a transient GitHub failure the effect worker posts it later, after the next consumed Turn result or within a minute, retrying with a growing delay of up to an hour. When GitHub refuses it for good, as for a locked, deleted, or transferred Source Issue, Omnigrex logs a warning once and stops trying, and the Started Work Item stays bound without the comment. See [Started Work Items](../reference/repository-configuration.md#started-work-items) |
| The Dispatcher did not wake when a Started Work Item finished, stopped, or closed | The operator's coordinator log for the event's name. The Started Work Item's Workflow must send the event with `to: source`, and the Source Work Item's Stage must subscribe to it with `from: started`; `work_item.closed` needs only the subscription. An event that no Stage subscribes to, or whose Work Item no Dispatcher started, starts nothing and is logged. A Source Work Item in Human Handoff, completed, or cancelled refuses the event with `ATTEMPT_INACTIVE`, and a subscribing Stage that used up its `max_activations_per_attempt` refuses it with `BUDGET_EXHAUSTED`, which hands the Source Work Item off unless its `on_limit_exhausted` routes it. A newer event for the same Stage replaces a queued one, so the Dispatcher wakes once for both. See [Events to the Source Work Item](../reference/repository-configuration.md#events-to-the-source-work-item) |
| Model or thinking is rejected | Exact provider/model support in the selected image, supported thinking level, and matching operator credentials |
| A required skill is missing | Physical skill file, `read` and `skill` permissions, and the actual Change Proposal checkout as well as the default branch |
| Environment configuration fails | Exact registry digest, supported platform/capabilities, schema, and operator provisioning into the selected backend |
| A build fails although doctor passed | Working-revision mise configuration, network access, actual project tests, memory, and scratch capacity; doctor does not run the full build |
| Tool path configuration fails | Operator allowlist, supported variable names, directory references, and lifecycle values |
| Configuration change conflicts with a retained Session | Existing immutable Runtime Profile binding; ask the operator rather than editing state |

## Request operator help

Supply the repository, Work Item and Change Proposal links, relevant commits, the configuration file involved, and sanitized diagnostics.
Ask the operator to verify App access, exact images, provider availability, storage, and [health checks](../operators/health-and-diagnostics.md).
Do not add installation credentials to a repository configuration file to bypass a prerequisite failure.

## Verify the fix

The operator should obtain all-pass preflight and verify delivery when ingress or App settings changed.
For an environment change, qualify the project's actual build/tests in an isolated Work Item before promotion.
Keep existing image digests available for retained Participants.
To inspect a new Attempt's outcome on an open Work Item, resume it with `omnigrex:run` after a Human Handoff, or use a trigger that the Workflow lets reactivate it.
