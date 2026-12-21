# Configure Agent Profiles

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

## Create the team files

Publish one Profile for each invoked Workflow Role as a direct lowercase `*.md` child of `.omnigrex/team/` on the default branch.
Development uses `DEVELOPER` and `REVIEWER`.
Planning uses `PLANNER`, for the planning Stage of the [planned-development Workflow](planning-workflow.md), of the [new-Issue planning](new-issue-planning.md) template, or of your own Workflow Definition; see [planning](../users/planning.md).
Starting Work Items from a Source Work Item uses `DISPATCHER`, for the `dispatch` Stage of the [milestone template](deliver-a-milestone.md) or a Stage of your own Workflow Definition whose outcomes are of kind `done`, `needs_human_input`, or `blocked` and whose agent calls `create_work_item` and reads the Work Items it started with `list_work_items`; see [Started Work Items](../reference/repository-configuration.md#started-work-items).
The milestone templates also use separate `DEVELOPER` and `REVIEWER` Profiles for acceptance tests and for the integrity and correctness reviews, which [Deliver a milestone](deliver-a-milestone.md#copy-the-definitions-and-agent-profiles) lists.
Every Role's agent can read its Work Item's plan revisions and the plans it was started under with `get_plan`; a Stage whose agent must follow such a plan names it in its instructions, as [Pinned plans](../reference/repository-configuration.md#pinned-plans-and-get_plan) describes.
The filename is arbitrary; front matter defines Profile identity and Role.
A Workflow Stage names the Profile of its Turns, and the coordinator reads that Profile at the commit of the Attempt's Definition snapshot.
Several Profiles may share a Role, for example a quick and a thorough Reviewer named by different Stages.
Doctor validates every Profile, whether or not a Stage names it, and reports a Stage that names a missing Profile.
Doctor and binding share the validation of the Definitions, with their label and state indicator rules, and the Profiles; binding also rejects labels for reasons doctor cannot see, and doctor also qualifies runtimes and environments, as the [reference](../reference/repository-configuration.md#agent-profiles) describes.

A Developer Profile can start with:

```yaml
---
name: developer
role: DEVELOPER
runtime: pi-rpc/v2
model: openai/gpt-4.1
permissions:
  read: allow
  edit: allow
  write: allow
  bash: allow
  grep: allow
  find: allow
  ls: allow
  skill: allow
---
Follow the repository's implementation guidance and the current Stage objective.
Explain blockers clearly and report the verification actually performed.
```

Choose a provider/model supported by the selected Pi image and deployment credentials.
The example is not a provider/model allowlist.
For the Reviewer, use a distinct `name`, `role: REVIEWER`, and deny or omit `edit` and `write`.
For the Dispatcher, use `role: DISPATCHER` and deny or omit `edit` and `write` too: discovery rejects a Reviewer or Dispatcher Profile that allows either.
Give each Profile the reading, shell, and skill permissions its repository procedures need.

See the [field reference](../reference/repository-configuration.md#agent-profiles) for validation, optional thinking levels, and supported local permissions.
Omitted permissions default to deny.
Unknown fields and permissions fail discovery.

The optional `thinking` field accepts Pi's native levels, including `max` where the selected model supports it.
`max` and `xhigh` are distinct: neither is automatically mapped or downgraded to the other.
Preparation and doctor query the actual runtime's supported levels and reject unsupported or silently clamped selections before prompting.

## Write repository preferences

Use the body for repository preferences, personality, communication style, and skill selection.
Put reusable engineering procedures in [skills](repository-skills.md).
Omnigrex supplies platform rules, the current Stage objective, completion criteria, and purpose-specific guidance.

Guidance precedence is platform/Stage contracts, operator Role guidance, operator common guidance, then repository preferences.
Actual capabilities and transitions remain code-enforced.
Local `bash` executes trusted repository code and is not a security boundary against arbitrary file edits.
MCP authority is enforced separately from local permissions.

## Understand updates

Profiles are loaded from the latest default-branch commit before each Agent Turn, with directory listing and every file pinned to that same commit.
A feature branch cannot replace the Reviewer Profile that reviews it.
A file can move without changing identity if its front matter `name` remains unchanged.
Every direct Markdown file is configuration, so do not put a README in `.omnigrex/team/`.

An existing Agent Participant keeps its durable Profile identity and immutable Runtime Profile binding.
A configuration change that conflicts with that binding never migrates its Session.
Never put credentials or private endpoint secrets in a Profile.

Ask the operator to run repository preflight after publishing configuration.
Next: [Repository skills](repository-skills.md).

## Set a per-Turn safety ceiling

Use optional `max_steps: 100` in Profile front matter, or `max_steps: unlimited` to override a finite operator fallback.
Omission inherits the operator setting when the coordinator requests an Agent Turn, which fixes the budget in the Turn request.
See [Agent Turn step budgets](../reference/agent-step-budgets.md) for the reserved tool-free summary, validation bounds, lifecycle, and diagnostics.
