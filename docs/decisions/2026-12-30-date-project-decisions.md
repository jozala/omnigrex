---
status: Accepted; amends 0001
date: 2026-12-30
decision-makers: [jozala]
---
# Identify new project decisions by date and title

## Context
Parallel Work Items chose the same next decision number, and appending to the shared index table forced approved Change Proposals through renumbering, CI, and review again.
Different titles allowed duplicate numbers to merge without a Git conflict.
[W-8](https://github.com/jozala/omnigrex/issues/441) specifies the replacement policy.

## Decision
Name new records `YYYY-MM-DD-short-title.md`, with a valid calendar date and a lowercase kebab-case title of at most 40 characters.
The complete filename without `.md` is the permanent identifier, including in code comments; dates alone are not identifiers.
Never rename existing records or add numbered ones.
Preserve the 129 numbered records and unused 0035; plain 0062 denotes the conversation-reference decision, while the storage decision requires its full numbered identifier.

Keep the full status and relationships on one front-matter line.
An amendment or supersession updates both records' statuses, retaining existing wording and relationships; historical numbered pairs need no backfill.
Replace the committed decision table with the plain grep commands in the [decision log](README.md), keeping the ADR table.
Validate names, metadata, references, and reciprocal relationships involving dated records in the existing documentation checks.
This amends [0001](0001-keep-a-project-wide-decision-log.md), not its requirement to retain consequential rationale.

## Rationale
A shared number allocator or generated committed table would retain a coordination point between independent Pull Requests.
Date-and-title paths make Git detect identical identifiers without a service, and direct grep avoids tooling installation and ambiguous reference parsing in an index generator.

## Consequences
Independent new decisions no longer edit a shared index.
Changes to the same older record can still conflict; its amendment history must remain visible.
The validation test is a safety net, not proof against merges made after a check ran.
Merge the migration while no other open Pull Request adds or changes decisions, and update older branches before merging any new numbered record.
Filter the index as it grows beyond agent output limits.
