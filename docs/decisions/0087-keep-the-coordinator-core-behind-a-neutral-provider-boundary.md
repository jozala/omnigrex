---
status: Accepted; amended by 0106, 0108, and 0109
date: 2026-12-11
decision-makers: [Mariusz]
---
# Keep the coordinator core behind a neutral provider boundary

[Decision 0106](0106-own-work-items-in-omnigrex.md) amends this record: it replaces the one provider of a Work Item with a Code Host and an optional GitHub collaboration integration; until milestone M8 delivers it, the behavior below stays.
[Decision 0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) amends it too: beside `omnigrex_event`, `omnigrex_action` is a trigger of the core.
[Decision 0109](0109-own-reviews-in-omnigrex.md) removes the evidence watermarks: the core keeps the Reviews and verifies review evidence itself, and `review` is a trigger of the core instead of `github_pull_request_review`, which was one of the provider.

## Context
The configurable coordinator first grew inside `internal/coordinator` with GitHub woven through it: intake, labels, checks, review evidence, Turn preparation, and the agents' MCP scopes.
Omnigrex should be able to serve another collaboration system later without rewriting Workflow coordination, and the core's tables must not become GitHub-shaped ([decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md)).
Mariusz settled the boundary on 2026-12-11 (phase-two plan Q29, Q30, Q33).

## Decision
The core defines neutral contracts in `internal/coordinator/integration` and imports no provider package, directly or transitively; a dependency test enforces it (Q29).
The GitHub provider in `internal/provider/github` implements them: triggers, actions, presentation, the `github_checks` evaluation, outcome evidence, Work Item reads, the collaboration channel, Turn preparation and prompt content, and the agents' MCP scopes, ports, and recovery.
A Work Item has one provider in phase two.
Provider kinds keep provider-prefixed names, `omnigrex_event` is the only core trigger and action, and the JSON Schema is generated from the core and the registered providers (Q30).
A provider declares the outcome evidence it can verify, and a Definition using an outcome kind its provider cannot verify fails validation (Q33).
The agents' MCP tools are outside this boundary and keep their GitHub vocabulary.
Provider state is opaque to the core: a Work Item's subject, its Change Proposal reference, evidence watermarks, and checks state are stored and passed byte for byte, and only the provider decodes them.
A Definition set is valid as a whole, so one Definition without a `workflow.started` Stage refuses binding, resume, and reactivation of every Workflow of the repository, as `omnigrex doctor` fails it.

## Rationale
Opaque references keep the core free of provider shapes without a second mapping layer, and they keep provider state out of core tables.
Whole-set validation lets binding and doctor share one repository-configuration check.

## Consequences
A second provider needs work that this decision only names:
- provider rules applied per provider through the `definition.Provider` validation hook, instead of the global `definition.RegisterRule` that the GitHub label rules use until V12;
- kinds tagged with their provider, so a Definition cannot use another provider's kinds;
- Q30 prefix enforcement when a kind is registered;
- a core free of the remaining GitHub assumptions: it still refuses a Change Proposal Stage whose Role Policy lacks the `open_pr` tool, and it passes numbered Change Proposals to the provider.
The Attempt's presentation labels remain a provider requirement until V12 replaces them with Definition indicators.

## Links
- [Phase-two plan, section 3.14](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#314-provider-boundary)
- [Decision 0083](0083-own-workflow-states-and-project-them-on-github.md)
