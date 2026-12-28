# Write or change a Workflow

[Repository-owner guide](README.md) · [Choose a Workflow](choose-a-workflow.md) · [All members](../reference/workflow-definition-members.md)

A Workflow is one YAML file, `.omnigrex/workflows/<name>.yaml`, and the file name is its name.
It lists Stages; each says what starts it, who works in it, and what may come out of it.
An outcome can emit an event, and the event starts the next Stage.

Often the quickest way is to change a [template](choose-a-workflow.md).
This page builds a small Workflow from nothing, so that you can read and change any of them.

## 1. Start with one Stage

This Workflow lets a Developer fix the documentation and open a pull request:

```yaml
version: 1

stages:
  fix:
    profile: developer
    instructions: >-
      Fix the documentation as the description of the Work Item asks.
      Change no code.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        description: Declare once the Change Proposal that you published fixes everything that the Work Item asks for.
        ends_attempt: true
      needs_input:
        kind: needs_human_input
        description: Declare after you asked the humans a question with request_clarification and need their answer to continue.
      blocked:
        kind: blocked
        description: Declare when you cannot continue without a human decision or intervention; your summary explains what you need.
```

- **`triggers`**: `workflow.started` is the built-in event of the start.
  One Stage of every Workflow has to have it.
- **`profile`**: the `name` of an [Agent Profile](configure-agents.md) in `.omnigrex/team/`, whose Role decides which [outcomes](../reference/workflow-outcomes-and-actions.md) it may declare and which [tools](../reference/agent-tools.md) it has.
- **`instructions`**: what this Stage is for.
  The agent also gets the guidance of its Role and the text of its Profile, so do not repeat those.
- **`inputs`**: what stands in the prompt; `work_item` is the description with the conversation.
- **`outcomes`**: the only ways in which the agent can end the Stage.
  Write each `description` for the agent, because it chooses by it.
  Give every agent Stage a `needs_human_input` and a `blocked` outcome; without them, an agent that cannot go on has no honest way out.
- **`ends_attempt: true`**: the Workflow has reached its result.

## 2. Add a check and a repair

Next, let Omnigrex wait for the checks of the pull request, and let the Developer repair what fails:

```yaml
version: 1

stages:
  fix:
    profile: developer
    instructions: >-
      Fix the documentation as the description of the Work Item asks.
      Change no code.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        description: Declare once the Change Proposal that you published fixes everything that the Work Item asks for.
        actions:
          - omnigrex_event: proposal.published
      needs_input:
        kind: needs_human_input
        description: Declare after you asked the humans a question with request_clarification and need their answer to continue.
      blocked:
        kind: blocked
        description: Declare when you cannot continue without a human decision or intervention; your summary explains what you need.

  ci:
    kind: github_checks
    checks: required
    deadline: 1h
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        ends_attempt: true
      failed:
        actions:
          - omnigrex_event: ci.failed

  repair:
    profile: developer
    instructions: >-
      Improve the Change Proposal: do what the person asks for, if a person
      started you, and otherwise repair the failing checks, whose diagnostics
      you read first.
    inputs: [work_item, change_proposal, {event: {optional: true}}, {comment: {optional: true}}]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: ci.failed
      - omnigrex_action: polish
        description: Improve the wording once more, as you describe it.
        input: required
        reactivates: [completed]
    outcomes:
      published:
        kind: change_proposal_published
        description: Declare once you published the improved Change Proposal.
        actions:
          - omnigrex_event: proposal.published
      needs_input:
        kind: needs_human_input
        description: Declare after you asked the humans a question with request_clarification and need their answer to continue.
      blocked:
        kind: blocked
        description: Declare when you cannot continue without a human decision or intervention; your summary explains what you need.
```

```mermaid
flowchart LR
  fix -->|proposal.published| ci["ci: checks"]
  ci -->|failed| repair
  repair -->|proposal.published| ci
  ci -->|passed| done["Completed"]
  person(["A person: polish"]) -.-> repair
```

- **Events connect Stages.**
  You choose their names, such as `proposal.published`: lowercase words joined by dots.
  Exactly one Stage subscribes to each event.
  When none does, nothing starts, and the Work Item is idle until a person acts.
- **`kind: github_checks`** is a Stage without an agent.
  [Merge](../reference/merge-stage.md) and [publish](../reference/publish-stage.md) Stages are the other two of this sort.
- **`max_activations_per_attempt`** is the budget of a Stage, 1 without it.
  A Stage in a loop needs more, and the budget is what ends the loop: the third failure here moves the work to [Human Handoff](../users/human-handoffs.md).
- **`omnigrex_action`** gives people a button in the UI, and the command `/omnigrex polish` on an Issue.
  With `reactivates: [completed]` it works after the Workflow has completed, too.
- **Optional inputs**: a failed check brings an `event` and no `comment`, and a person's action the other way round, so `repair` takes both as `optional`.
  Without that, Omnigrex rejects the Definition.

## 3. Check it before you merge

A mistake in one Definition makes **every** Workflow of the repository unusable until it is corrected, so check before you merge.

1. Get the [JSON Schema](../reference/commands.md#workflow-schema) of your installation from the operator:

   ```sh
   docker compose exec -T orchestrator /usr/local/bin/omnigrex workflow-schema > workflow-definition.schema.json
   ```

   Do not save it in `.omnigrex/workflows/`, where every file has to be a Definition.
2. Validate your file against it, with any JSON Schema validator that reads YAML and knows draft 2020-12.
   An editor with a YAML language server does it while you write, when the first line of the Definition names the schema:

   ```yaml
   # yaml-language-server: $schema=../../workflow-definition.schema.json
   ```

3. Look for what the schema cannot see:

   - each `profile` exists in `.omnigrex/team/`, and its Role may declare the outcomes of the Stage,
   - one Stage starts on `workflow.started`,
   - a Stage subscribes to each event that shall start one, because Omnigrex accepts an event without a subscriber,
   - an outcome with `ends_attempt: true` emits no event that a Stage subscribes to, and
   - every trigger of a Stage supplies its [required inputs](../reference/stage-inputs.md).

4. Merge, and ask the operator to run [doctor](../operators/health-and-diagnostics.md#repository-preflight) at once.
   It applies all the rules, but only to your default branch, and names the file and the reason.
   If it fails, correct the file or revert the merge.

Work that already runs is safe from a mistake until somebody resumes it, because it keeps the Definition that it started with.
Try a larger change in a repository for tests first, which the operator connects like any other.

## 4. Try it

Start the Workflow on a small Work Item, and watch its page: the timeline names each Stage as it starts, and then its outcome.
When a Stage does not start, or work stops, see [Troubleshoot repository setup](troubleshooting.md) and [Human handoffs](../users/human-handoffs.md).

## When a change counts

A change of a Definition or an Agent Profile counts from the next Attempt, after it is on the default branch.
Resuming a Work Item starts one, so a stopped Work Item gets the correction when you resume it.
[When a change takes effect](../reference/repository-configuration.md#when-a-change-takes-effect) has the other files.

Next: [What people see of your Workflow](README.md#what-people-see-of-your-workflow).
