---
status: Accepted; amends ADR 0011 and 0081
date: 2026-12-11
decision-makers: [Mariusz]
---
# Record the Agent Profile content hash per Turn instead of its canonical configuration

## Context
[ADR 0011](../adr/0011-discover-repository-agent-profiles-and-select-separately.md) required every Agent Turn to retain the exact source path, commit, content hash, and canonical Profile configuration as provenance, and [decision 0081](0081-bind-agent-stages-to-named-agent-profiles.md) kept that requirement.
In the configurable coordinator each Attempt pins the commit of its Workflow Definition snapshot, and every Turn re-reads its Agent Profile by name at that commit.
The stored canonical configuration therefore repeats what the repository already holds at a commit the Attempt records.
Mariusz settled this in the phase-two legacy-loss review (plan LL7).

## Decision
A Turn's provenance is its Stage, its Agent Profile name, the Attempt's pinned commit, and `profile_sha256`, the lowercase hex SHA-256 of the Profile file's bytes, recorded in the Turn's intent.
The coordinator no longer stores the canonical Profile configuration per Turn.
The Profile is re-read at the Attempt's pinned commit whenever the Turn runs, so a Profile changed on the default branch never changes a running Attempt.
This amends ADR 0011's provenance consequence and the provenance clause that decision 0081 kept; their discovery and selection rules stay.

## Rationale
The commit and the content hash identify the exact Profile bytes, and the repository is the authority for their content.
The hash still proves which Profile a Turn ran if the file is later rewritten at another commit, which is the property the canonical copy was kept for.
Storing a second canonical copy per Turn duplicated repository content in the database without a reader in the configurable coordinator.

## Consequences
Investigating a Turn's Profile means reading the Profile at the Attempt's commit and comparing its SHA-256 with the Turn's `profile_sha256`.
A force-pushed history that drops the pinned commit loses the Profile's content, but the hash still detects a substituted file.
Slice V11 of the phase-two plan records the hash.

## Links
- [Phase-two plan, section 3.12 and LL7](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md)
- [ADR 0011: Discover repository Agent Profiles and select separately](../adr/0011-discover-repository-agent-profiles-and-select-separately.md)
- [0081: Bind agent Stages to named Agent Profiles](0081-bind-agent-stages-to-named-agent-profiles.md)
