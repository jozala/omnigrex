# Repository configuration reference

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

## File authority

| Path | Source revision | Purpose |
| --- | --- | --- |
| `.omnigrex/team/*.md` | One pinned latest default-branch commit before each Turn | Required Agent Profiles |
| `.omnigrex/workflows/<name>.yaml` | The default-branch commit that binds the Issue | Workflow Definitions, validated against [`omnigrex workflow-schema`](commands.md#workflow-schema) |
| `.omnigrex/github.yaml` | Same commit as the Workflow Definition | Optional [GitHub settings](#github-settings) |
| `.omnigrex/environment.yaml` | Same commit as Profiles | Optional image/platform/capability request for new Participants |
| `.omnigrex/review-policy.yaml` | One trusted default-branch revision per logical admission request | Optional Reviewer scheduling policy; only doctor validates it, because review admission is not available on this branch |
| `.omnigrex/turn-configuration.yaml` | Same commit as Profiles | Optional disk-backed tool-path requests for configured Roles |
| `.agents/skills/<name>/SKILL.md` | Prepared working checkout | Explicitly authorized engineering procedures |
| `mise.toml` and its scripts/hooks | Actual working checkout | Repository tool installation and activation |

Default-branch configuration authority does not imply default-branch skills or tool installation during Change Proposal review.
Unknown configuration is rejected rather than silently ignored.

## Agent Profiles

| Field | Contract |
| --- | --- |
| `name` | Stable repository-local identity, lowercase letters/digits/hyphens/underscores |
| `role` | Role ID, `DEVELOPER`, `REVIEWER`, or `PLANNER` |
| `runtime` | `pi-rpc/v2` |
| `model` | Exact `provider/model` supported by the image and supplied credentials |
| `thinking` | Optional `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, or `max`; vocabulary validity is distinct from model-specific support, verified against the actual Pi runtime |
| `max_steps` | Optional positive decimal integer (1..2147483647) or `unlimited`; omission inherits the operator default; see [step budgets](agent-step-budgets.md) |
| `permissions` | Nonempty map of supported local permission names to `allow` or `deny` |

Supported local permissions are `read`, `edit`, `write`, `bash`, `grep`, `find`, `ls`, and `skill`.
Omitted permissions default to deny; Reviewer `edit`/`write` cannot be allowed.
MCP capabilities are authorized independently.
Delegation, unknown Profile fields, and unknown permissions are unsupported.
Every direct lowercase Markdown child of `.omnigrex/team/` is treated as configuration.
A Workflow Stage names the Profile of its Turns; the coordinator reads it at the commit of the Attempt's Definition snapshot.
Development requires Developer/Reviewer Profiles; [planning](../users/planning.md) was removed with the legacy coordinator, so a Planner Profile is not used on this revision.
Doctor validates configured Profiles but does not require the optional Planner Profile.

`max` is Pi's native maximum reasoning level and is distinct from `xhigh`; neither is substituted for the other.
A valid vocabulary value passes discovery, but the selected model must also advertise it through `get_available_thinking_levels`.
Unsupported or silently clamped selections fail during runtime preparation and doctor before any prompt is admitted, without fallback or downgrade.

The body follows strict YAML front matter and holds preferences/instructions.
Filename changes preserve identity when `name` remains unchanged.
Do not put secrets or a directory README among the Profiles.
See [configuration examples](../repository-owners/configure-agents.md).

## GitHub settings

`.omnigrex/github.yaml` is optional strict YAML of at most 16 KiB with exactly one document.

| Field | Contract |
| --- | --- |
| `version` | `1` |
| `labels.completed` | Optional label name of 1 to 50 characters that marks a completed Attempt on the Issue; the default is `omnigrex:completed` |
| `labels.human_handoff` | Optional label name of 1 to 50 characters that marks an Attempt in Human Handoff on the Issue; the default is `omnigrex:human-handoff` |

An invalid file rejects the binding like an invalid Workflow Definition, and unknown fields are rejected.
Omnigrex manages both labels in every state of the latest Attempt: the Issue has the completed label only while that Attempt is completed and the Human Handoff label only while it is in Human Handoff, so Omnigrex removes either one, whoever added it, at any other time.

`labels.completed` and `labels.human_handoff` never name another label that Omnigrex owns: a binding label `omnigrex:workflow:<name>`, `omnigrex:run`, `omnigrex:plan`, or the other projected label, renamed or by default.
No Workflow Definition names a label that Omnigrex owns as a Stage `status_label` or in a `github_label_add` or `github_label_remove` action, hooks included: a binding label, `omnigrex:completed`, `omnigrex:human-handoff`, `omnigrex:run`, `omnigrex:plan`, or the COMPLETED or Human Handoff label that this file names.
Two Stages never share a status label, no label action names a Stage status label, which the coordinator projects, and no `omnigrex_event` action emits the built-in `workflow.started`.
The hooks of a Human Handoff, a Stage's `on_limit_exhausted` and the Workflow's `on_handoff`, emit no `omnigrex_event`, since an Attempt in Human Handoff activates no Stage.
Label names are compared without regard to case, as GitHub compares them, and a Definition that breaks one of these rules rejects the binding like any invalid Definition.

## CI gate (`github_checks` Stages)

A Stage of `kind: github_checks` gates the Workflow on the checks of the Work Item's Change Proposal.
It runs no Turn and holds no Participant: while it waits, it is the Attempt's one active activation, shows its optional `status_label`, and admits no Turn.

```yaml
ci:
  kind: github_checks
  status_label: omnigrex:waiting-for-ci
  checks: required
  deadline: 60m
  triggers:
    - omnigrex_event: proposal.published
    - omnigrex_event: fix.published
  outcomes:
    passed:
      actions:
        - omnigrex_event: ci.passed
    failed:
      actions:
        - omnigrex_event: ci.failed
```

| Member | Contract |
| --- | --- |
| `checks` | Either `required`, the checks that the Change Proposal's base branch requires through branch protection and rulesets, read once per activation at the first poll that reads them all, or a non-empty list of unique selectors |
| `checks[].name` | A check run name or commit status context of at most 256 characters, on one line and without leading or trailing white space |
| `checks[].source` | Optional `check` or `status`; without it, both a check run and a commit status of the name count |
| `checks[].app_id` | Optional ID, of at least 1, of the GitHub App that must produce the check run; a selector with it matches check runs only, because a commit status has no App, so it cannot have `source: status` |
| `deadline` | How long after its activation starts the Stage waits, a duration of whole seconds from `1s` to `2h`, such as `60m` or `1h30m` |
| `outcomes` | `passed` and `failed`, and optionally `timed_out`, each with optional `actions` and `ends_attempt` and no `kind` |

A `github_checks` Stage also takes `on_start`, but no `profile`, `instructions`, `inputs`, `max_activations_per_attempt`, or `on_limit_exhausted`.
Every trigger of the Stage must carry a Change Proposal head, so `workflow.started` and the events of hooks cannot activate it.
The Stage has no activation budget, and only the events of agent Stages may activate it, so the budgets of the agent Stages that re-trigger it, such as a CI repair Stage, bound the loop.
Budgets are per Attempt: a passing CI run does not reset the budget of a repair Stage.

The coordinator decides the outcome from its own read of GitHub with the Developer App, never from an agent.
It polls every 15 seconds the Pull Request head, the verified test merge of that head, and the check runs and commit statuses of both.
`passed` needs every selected check to conclude `success`, `neutral`, or `skipped`, or a commit status to be `success`.
`failed` follows as soon as one selected check concludes `failure`, `cancelled`, `timed_out`, `action_required`, `stale`, or `startup_failure`, or one selected commit status is `failure` or `error`, even while others are still running.
A newer pending rerun of the same producer supersedes an older result.
Checks that the selection does not name never decide the Stage, and missing results, pending checks, unknown conclusions, and evidence that cannot be read wait.
A selector without `source` waits while either the check runs or the commit statuses of the commit cannot be read.
With `checks: required` and a base branch that requires no check, every observed check is selected, and the Stage passes once one minute has passed since its evaluation started.
When the Change Proposal head moves while the Stage waits, the evaluation restarts on the new head, and results of the old head no longer count; the deadline is not extended.
A move of the base branch that changes the head's base or test merge commit restarts the one-minute wait of a base branch that requires no check in the same way.
The required checks of `checks: required` do not change during an activation: a check that branch protection starts or stops requiring later counts only for the next activation.
The Work Item's Change Proposal records the head branch, the base branch, and the repository that the Developer opened the Pull Request with, and they never change afterwards.
When a poll finds the Pull Request closed, merged, replaced, moved to another repository, retargeted to another base branch, or with another head branch, the Stage decides no outcome and moves the Work Item to Human Handoff with cause `CHANGE_PROPOSAL_CHANGED`, even when that happened before the Stage's first poll or during an earlier repair.
When the checks can never be read, because the Stage is missing from the Attempt's Definition snapshot, the Work Item has no Change Proposal, or the Work Item's Issue or Change Proposal reference cannot be decoded, the Stage moves the Work Item to Human Handoff at once with cause `CHECKS_UNREADABLE`.
A GitHub read that fails, such as a server error, only delays the decision to a later poll.
When the deadline passes first, the Stage ends with `timed_out` and runs its actions, or, without a `timed_out` outcome, moves the Work Item to Human Handoff with cause `CHECKS_TIMED_OUT`.
When a read was unavailable at the deadline, the summary of `timed_out` or the handoff detail names it instead of reporting checks that did not finish.

The events of the outcome carry the evaluated head, so a Stage they activate may take the `change_proposal` and `event` inputs.
Its event input names the source Stage, the head, the outcome, and a summary of at most 4000 characters: for `failed`, at most eight failing selected checks, each counted once even when it failed on the head and on the test merge, with their source, ID, commit, conclusion, and https link, each value bounded and with markup characters replaced, as many whole entries as the bound holds, followed by the number of failing checks the summary omitted; for `passed`, no check names.

## Environment

| Field | Contract |
| --- | --- |
| `version` | `1` |
| `image` | Exact untagged registry `@sha256:` digest |
| `platform` | Supported Linux guest platform, `linux/amd64` or `linux/arm64`; native deployment requires amd64 |
| `requirements` | Backend-supported capability names |

Docker accepts `process-isolation` and `tool-installation`.
Microsandbox additionally accepts `hardware-isolation` and `nested-containers`.
An absent file selects the deployment golden image for new Participants.
Participants retain immutable exact contracts and do not rebind after edits.
See [environment construction and promotion](../repository-owners/development-environments.md).

## Tool paths

`version: 1` declares `environment-paths.directories` and `environment-paths.environment`.
Each directory name matches `[a-z][a-z0-9-]{0,63}` and specifies `lifecycle: turn` or `assignment`.
Each environment entry has a unique approved `name` and references a declared `directory`.
The nonempty file is limited to 64 KiB, at most 64 directories and 128 environment entries, and exactly one YAML document.
Variable names use shell identifier syntax, at most 128 characters, and must be operator-allowlisted.

Reserved prefixes include `PI_`, `OMNIGREX_`, `MISE_`, `XDG_`, `LD_`, `DYLD_`, and `GIT_`.
Reserved individual variables include `PATH`, `HOME`, `ENV`, `BASH_ENV`, `SHELLOPTS`, `PYTHONPATH`, `PYTHONHOME`, `NODE_OPTIONS`, `BUN_OPTIONS`, `JAVA_TOOL_OPTIONS`, and `SSL_CERT_FILE`.
The exact validator is [internal/turnconfig/config.go](../../internal/turnconfig/config.go).
See [tool-path examples and lifecycle](../repository-owners/tool-paths-and-caches.md).

## Git identity and review artifacts

Workspace preparation sets repository-local `user.name=Omnigrex` and `user.email=agent@omnigrex.invalid` without changing global configuration or existing commits.
New Participant comments, reviews, and inline findings receive the visible Profile/Role signature; the hidden idempotency marker follows it.

`request_review` publishes a signed PR summary identifying the exact head before its terminal handoff succeeds.
This applies to initial and requested-changes Turns; agents should not duplicate the summary or reopen an existing PR.
Uncertain responses reconcile exact marker/summary/signature rather than blindly post again; holding a successor Stage until publication is confirmed is coordinator behavior that is not available on this branch.
`get_handoff` returns the latest successful scoped handoff for the PR/head or `null`, including ID, head, summary, time, and `publication_confirmed`.
Historical internal-only handoffs remain readable with `publication_confirmed=false` and are not retroactively described as published.
Reviewer summaries are claims to verify; inline findings use `submit_review.comments` and bodies hold findings without valid diff locations.

## Review scheduling

> **Legacy Workflow.** Orchestrator-side CI-qualified review admission was removed with the legacy coordinator, so on this revision only doctor validates `.omnigrex/review-policy.yaml`; the scheduling contract below records the legacy behavior.
> See the [current status](../README.md#current-status).

`.omnigrex/review-policy.yaml` is optional and is read from one trusted default-branch revision for each new logical review-admission request, never from the PR head.
An accepted Developer handoff, synchronization after a previous Reviewer Turn, or explicit human reactivation creates a new request.
Infrastructure retries reuse the existing policy, selected inventory, and absolute deadline, with fresh CI observations.
Configuration edits affect new requests, not a wait already in progress; Profiles, tools, credentials, and Runtime Profiles keep their separate revision rules above.

Default configuration:

```yaml
version: 1
review:
  start: after_ci
  ci:
    selection: github_required
    timeout: 2h
    registration-grace: 60s
```

`start: immediate` is the explicit bypass: it skips CI observations, registration grace, and CI waiting.
`after_ci` admits selected check conclusions `success`, `neutral`, and `skipped`, or legacy status `success`, preserving their literal conclusions.
A current selected `failure`, `cancelled`, `timed_out`, `action_required`, `stale`, `startup_failure`, or legacy failure/error routes to the Developer without a Reviewer verdict.
A definitive matched failure can route before unrelated checks finish; newer pending reruns supersede older results from that producer.
Unknown conclusions, missing results, pending checks, and unavailable evidence wait without an Agent.
At the absolute deadline, incomplete evidence creates Human Handoff, not Reviewer admission or a claim of code failure.

Each Workflow Attempt permits three automatic CI-repair dispatches since its last fully successful admission; a fourth needed repair hands off to a human.
Only complete nonempty selected evidence whose results are all literally successful resets usage, atomically with Reviewer allocation.
Neutral/skipped admission, no CI, bypass, and head changes do not reset usage.
CI repairs are independent of actual Review Cycles and infrastructure retries; successful resets can allow more than three total repairs in one Attempt.

`selection: github_required` freezes the first complete discovery of current effective classic protection and active/inherited branch rules, retaining source and App constraints.
Unavailable or incomplete discovery is retried under the original deadline; it cannot establish a frozen empty inventory.
Only successfully confirmed empty requirements fall back to all relevant observed CI.
That fallback cannot release before registration grace, even after a fast terminal check; no observed CI after successful grace produces an explicit no-CI reason.
Missing required checks remain required after grace.
Unreadable or unsupported requirements are never treated as empty.

To choose an explicit inventory:

```yaml
version: 1
review:
  start: after_ci
  ci:
    selection: explicit
    timeout: 45m
    registration-grace: 60s
    checks:
      - context: build
        source: check
        app-id: 15368
      - context: external-validation
        source: status
```

`checks` must contain 1..100 unique selectors for explicit selection and must be absent otherwise.
`context` is a nonempty exact context name, at most 256 bytes, without surrounding whitespace, line breaks, or NUL.
`source` is `check` or `status`; optional positive `app-id` restricts check producer identity.
Statuses do not prove an integration App identity and cannot specify `app-id`.
Check and status contexts are distinct selectors, not interchangeable names.

Durations use Go duration syntax, resolve to whole seconds, and are not silently clamped.
Timeout must be 1 second..2 hours; grace must be 0..5 minutes and no longer than timeout.
These are orchestrator safety ceilings, not repository-granted execution capabilities.
The file must be one nonempty YAML document of at most 64 KiB with `version: 1`; unknown fields, null/empty scalar values, aliases, invalid selectors, and malformed durations are rejected.
Invalid configuration produces an actionable preparation failure, not a successful no-CI observation.

A waiting PR-head or verified test-merge change replaces the pending target, discards obsolete evidence, and restarts grace without extending the deadline or creating a second pending review.
No already-running Reviewer is restarted solely for same-head CI reruns or base movement.
The orchestrator never merges or rebases the Change Proposal to manufacture a CI run.
See [review scheduling operations](../operators/review-scheduling.md) and [Workflow visibility](../users/workflow-and-labels.md).
