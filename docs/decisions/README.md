# Project decision log

Record consequential product, engineering, operations, Workflow, and architectural decisions here.
Use the [decision-record skill](../../.agents/skills/omnigrex-decision-records/SKILL.md) for the writing process and canonical template.
An accepted decision is not a claim that its implementation has shipped; follow its linked plan or issue for delivery status.

## Decisions

New records use `YYYY-MM-DD-short-title.md`, with a valid calendar date and a lowercase kebab-case title of at most 40 characters.
The full file name without `.md` is the permanent identifier; always use it when referring to a dated decision, including in code comments.
Several records can share a date.
Never rename an existing record or add a numbered record.
The 129 numbered records retain their names, numbers, and links; 0035 remains unused.
Plain `0062` means `0062-use-short-conversation-references-and-explicit-assessments`.
Always refer to the other record as `0062-sample-mounted-storage-without-fleet-accounting`.

Read the index directly from the records; its output is never committed:

```sh
(cd docs/decisions && grep '^status:' *.md)
```

Find statuses that name a given decision:

```sh
(cd docs/decisions && grep '^status:.*0036' *.md)
```

Each record's front matter holds its full status on one line, for example `status: Accepted; amends 0036`.
When amending or superseding a decision, update the older record's status too, preserving its existing wording and relationships.
Concurrent Pull Requests that update the same older record can conflict; this is intentional so the older record shows its amendments.
Use plain `grep`, not a script or a `mise` task.
As the index grows, filter its output to fit the agent's output limit (roughly 50 KB at 500 records).

## Architectural decision records

These earlier records keep their own numbers.
New decisions use the log above; do not copy an existing record into it.

| Record | Status |
| --- | --- |
| [ADR 0001: Separate visible Workflow and execution state](../adr/0001-separate-visible-workflow-and-execution-state.md) | Accepted; superseded in part by [0106](0106-own-work-items-in-omnigrex.md); later changes to Stage Assignments noted in the record |
| [ADR 0002: Runtime protocol boundary](../adr/0002-use-acp-as-the-agent-runtime-boundary.md) | Superseded by [decision 0006](0006-use-pi-through-an-agent-specific-adapter.md) |
| [ADR 0003: Orchestrator owns session control](../adr/0003-orchestrator-owns-session-control.md) | Accepted; later changes to Stage Assignments and the human-control owner noted in the record |
| [ADR 0004: Mediate agent capabilities through MCP](../adr/0004-mediate-agent-capabilities-through-mcp.md) | Accepted |
| [ADR 0005: Use separate Developer and Reviewer GitHub Apps](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) | Accepted |
| [ADR 0006: Control Docker directly from the orchestrator](../adr/0006-control-docker-directly-from-the-orchestrator.md) | Superseded by [decision 0005](0005-separate-execution-backends-from-coordination.md) |
| [ADR 0007: Use code-defined Workflow Definitions and durable Attempt Stages](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md) | Superseded by [decision 0078](0078-own-workflow-definitions-in-the-repository.md); its reducer-injection clause was earlier superseded for Agent Turn results by [decision 0074](0074-publish-live-turn-results-for-a-registered-consumer.md) |
| [ADR 0008: Separate Stage Assignments from Agent Participants](../adr/0008-separate-stage-assignments-from-agent-participants.md) | Stage Assignment and Assignment Generation parts superseded by [decision 0082](0082-keep-one-participant-per-workflow-and-agent-profile.md) |
| [ADR 0009: Select GitHub App credentials by operation](../adr/0009-select-github-app-credentials-by-operation.md) | Accepted |
| [ADR 0010: Use one provider credential bundle before proxy mediation](../adr/0010-use-one-provider-credential-bundle-before-proxy-mediation.md) | Superseded by [decision 0007](0007-supply-provider-api-keys-through-disposable-files.md) |
| [ADR 0011: Discover repository Agent Profiles and select separately](../adr/0011-discover-repository-agent-profiles-and-select-separately.md) | Singleton selector superseded by [decision 0081](0081-bind-agent-stages-to-named-agent-profiles.md); Turn provenance amended by [decision 0090](0090-record-the-agent-profile-content-hash-per-turn.md); a Profile whose Role no Stage references no longer fails discovery |
| [ADR 0012: Load repository skills from the current checkout](../adr/0012-load-repository-skills-from-the-current-checkout.md) | Accepted |
