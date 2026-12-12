---
status: accepted
date: 2026-12-10
decision-makers: [Mariusz]
---
# Bind agent Stages to named Agent Profiles

## Context
[ADR 0011](../adr/0011-discover-repository-agent-profiles-and-select-separately.md) separated Agent Profile discovery from selection, and its initial selector required exactly one Profile for every Role that the code-defined Workflow Definition referenced.
With repository-owned Definitions ([decision 0078](0078-own-workflow-definitions-in-the-repository.md)), a Stage can name the Profile it runs directly.
Mariusz settled this in the phase-two design review (plan Q19).

## Decision
Every agent Stage names one Agent Profile in its `profile` member, loaded from `.omnigrex/team/` at the same commit as the Definition.
The Turn's Role is the Profile's Role, and its tool grant is the current Role Policy of that Role; a Stage can neither narrow nor widen the grant.
A Definition fails to load when a Stage names a Profile that the commit does not hold, or a Profile whose Role may not declare one of the Stage's outcome kinds.
Several Profiles may share a Role, and each Stage selects one by name.
This supersedes the singleton selector of ADR 0011.
ADR 0011's discovery rules stay: strict front matter with a stable `name` and one Role validated against the deployment Role Policy catalog, whole-load failure on an invalid Profile, and Profile provenance on every Agent Turn.
[Decision 0090](0090-record-the-agent-profile-content-hash-per-turn.md) amends that provenance: a Turn records the Profile's content hash instead of its canonical configuration.

## Rationale
Naming the Profile in the Stage lets one Workflow run, for example, a fast and a thorough Reviewer Profile in different Stages, which the singleton selector forbade.
Resolving Roles to Profiles separately was only needed while the Definition was code-defined and could not name repository Profiles.
Stage-level tool grants were rejected because the code-defined Role Policy remains the bound of agent authority.

## Consequences
The coordinator resolves Profiles by name and accepts several Profiles of one Role.
Slice F2d of the phase-two plan aligned repository preflight in `omnigrex doctor`: it resolves Profiles by name, accepts several Profiles of one Role, and loads every Profile and Workflow Definition at one commit with the coordinator's loader; the checks that binding applies on top of that load are not yet part of doctor.
Slice F2e-2 then moved those checks into the shared Definition loader, so doctor and binding share the validation of the Definitions, the Profiles, `.omnigrex/github.yaml`, and the projected labels; slice V12 removed the settings file, and its label rules became the state indicator rules of the Definitions ([decision 0089](0089-declare-state-indicators-in-the-workflow-definition.md)).

## Links
- [Phase-two plan, sections 3.3 and 3.12](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#33-stages)
- [0082: Keep one Agent Participant per Workflow and Agent Profile](0082-keep-one-participant-per-workflow-and-agent-profile.md)
