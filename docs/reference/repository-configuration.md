# Repository configuration reference

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

This page covers the files that Omnigrex reads from a repository.
The members of a Workflow Definition have [pages of their own](README.md#workflows).

## File authority

| Path | Source revision | Purpose |
| --- | --- | --- |
| `.omnigrex/team/*.md` | The default-branch commit that the Attempt started with | Required Agent Profiles |
| `.omnigrex/workflows/<name>.yaml` | The latest default-branch commit when a Workflow starts on the Work Item, and again for each later Attempt | Workflow Definitions, validated against [`omnigrex workflow-schema`](commands.md#workflow-schema) |
| `.omnigrex/environment.yaml` | The same commit | Optional image/platform/capability request for new Participants |
| `.omnigrex/turn-configuration.yaml` | The same commit | Optional disk-backed tool-path requests for configured Roles |
| `.agents/skills/<name>/SKILL.md` | Prepared working checkout | Explicitly authorized engineering procedures |
| `mise.toml` and its scripts/hooks | Actual working checkout | Repository tool installation and activation |

Unknown configuration is rejected rather than silently ignored.

## When a change takes effect

| You change | It counts |
| --- | --- |
| A Workflow Definition, an Agent Profile, `environment.yaml`, or `turn-configuration.yaml` | From the next Attempt, once it is on the default branch |
| The `runtime` or `model` of a Profile, or the environment | From the next Attempt, too, and the agent then starts with a fresh Agent Session, without the memory of the earlier one |
| A skill, or `mise.toml` with its scripts and hooks | When it is in the checkout that the agent works on, which can be the branch of the Change Proposal |

A running Attempt keeps the commit that it started with.
A person who resumes a Work Item starts a new Attempt, and so does a trigger with `reactivates` after the work ended, so a correction reaches stopped work when it goes on.
Settings of the installation are the operator's: a change of `.env`, of secrets, or of the [agent guidance](../operators/agent-policy.md) counts after the orchestrator was recreated.

The `development` template is this repository's [`.omnigrex/workflows/development.yaml`](../../.omnigrex/workflows/development.yaml); [Adopt the development Workflow](../repository-owners/development-workflow.md) explains how to copy and change it.
The `milestone` and `slice` templates, [`.omnigrex/workflows/milestone.yaml`](../../.omnigrex/workflows/milestone.yaml) and [`.omnigrex/workflows/slice.yaml`](../../.omnigrex/workflows/slice.yaml), deliver a milestone in slices; [Deliver a milestone](../repository-owners/deliver-a-milestone.md) explains them.

## Agent Profiles

| Field | Contract |
| --- | --- |
| `name` | Stable repository-local identity, lowercase letters/digits/hyphens/underscores |
| `role` | Role ID, `DEVELOPER`, `REVIEWER`, `PLANNER`, or `DISPATCHER` |
| `runtime` | `pi-rpc/v2` |
| `model` | Exact `provider/model` supported by the image and supplied credentials |
| `thinking` | Optional `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, or `max`; vocabulary validity is distinct from model-specific support, verified against the actual Pi runtime |
| `max_steps` | Optional positive decimal integer (1..2147483647) or `unlimited`; omission inherits the operator default; see [step budgets](agent-step-budgets.md) |
| `permissions` | Nonempty map of supported local permission names to `allow` or `deny` |

Supported local permissions are `read`, `edit`, `write`, `bash`, `grep`, `find`, `ls`, and `skill`.
Omitted permissions default to deny; Reviewer and Dispatcher `edit`/`write` cannot be allowed.
MCP capabilities are authorized independently.
Delegation, unknown Profile fields, and unknown permissions are unsupported.
Every direct lowercase Markdown child of `.omnigrex/team/` is treated as configuration.
A Workflow Stage names the Profile of its Turns; the coordinator reads it at the commit of the Attempt's Definition snapshot.
Several Profiles may share a Role, and each Stage names one of them.
A Planner Profile serves a Stage whose outcomes are of kind `plan_published`, `needs_human_input`, or `blocked`, such as the planning Stage of the [planned-development Workflow](../repository-owners/planning-workflow.md) or the `planning` Stage of the [new-Issue planning](../repository-owners/new-issue-planning.md) template.
A Dispatcher Profile serves a Stage whose outcomes are of kind `done`, `needs_human_input`, or `blocked`, and manages Work Items on the human's behalf by [starting Work Items](started-work-items.md) with `create_work_item` and reading their state with [`list_work_items`](started-work-items.md#reading-started-work-items).
It has no tool that writes to the repository or a Change Proposal, edits no files, and discards its workspace.
[Tools of the agents](agent-tools.md) lists the MCP tools of every Role.
Every Role holds [`get_plan`](started-work-items.md#pinned-plans-and-get_plan), which reads the Work Item's plan revisions and the plans it was started under.
Doctor and binding share the validation of the repository configuration: the coordinator's Definition loader with the GitHub provider's rules, at one default-branch commit.
It covers every Workflow Definition with the rules of its labels and [state indicators](workflow-definitions.md#state-indicators), and every Agent Profile, whether or not a Stage names it.
A configuration that fails this validation fails doctor and makes binding reject the label with the same reason.
Binding also rejects a label for reasons doctor cannot see, since they depend on the label or the Issue: a repository without Workflow Definitions, a label that names no Workflow of the default branch, a Workflow whose [`started_by`](started-work-items.md) lists no `human`, a closed Issue, an active Attempt of another Workflow, and a Change Proposal that was merged.
Doctor also qualifies each Profile's runtime and the repository's development environment, which binding does not check.
Every Definition must have a Stage that `workflow.started` activates, since it could never start otherwise.
A Definition without one makes the whole set of Definitions invalid, as any invalid Definition does: doctor fails, the binding of every Workflow of the repository is rejected, and a resume or reactivating trigger of any Work Item of the repository is refused.
A repository without Workflow Definitions passes the check with a notice, since its binding labels will be rejected.

`max` is Pi's native maximum reasoning level and is distinct from `xhigh`; neither is substituted for the other.
A valid vocabulary value passes discovery, but the selected model must also advertise it through `get_available_thinking_levels`.
Unsupported or silently clamped selections fail during runtime preparation and doctor before any prompt is admitted, without fallback or downgrade.

The body follows strict YAML front matter and holds preferences/instructions.
Filename changes preserve identity when `name` remains unchanged.
Do not put secrets or a directory README among the Profiles.
See [configuration examples](../repository-owners/configure-agents.md).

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
Each Turn reads the file at its Attempt's commit; a new Participant's Agent Session is provisioned on the qualified environment it requests, and an invalid file runs no Turn on any image: the binding is rejected, or the Attempt moves to Human Handoff.
Participants retain immutable exact contracts and do not rebind after edits.
A Participant records its runtime binding, the Agent Profile's `runtime` and `model` with the environment, at its first Turn.
When a later Attempt's commit changes that binding, the Agent Profile runs as a new Agent Participant with a fresh Agent Session; an unchanged binding keeps the Participant and its Session.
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

A Turn ends its Stage only by declaring an outcome through `complete_stage` with a summary, and the summary appears on the Pull Request only when an outcome action of the Workflow posts it ([decision 0086](../decisions/0086-hand-off-between-stages-only-through-stage-outcomes.md)).
Inline findings use `submit_review.comments`, and review bodies hold findings without valid diff locations.
