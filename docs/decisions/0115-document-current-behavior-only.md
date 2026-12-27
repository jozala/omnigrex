---
status: accepted
date: 2026-12-27
decision-makers: [Mariusz]
---
# Document current behavior only

## Context
The guides described removed behavior, former names, and one-time migrations next to current instructions.
Nobody depends on an earlier version yet, so this text helped no reader and hid what a new user needs.
Plans and evidence that no decision cites had also accumulated, with redirect pages for links that nobody uses.

## Decision
Guides, reference pages, and the comments of shipped files describe only what the current version does.
A page or a passage about removed behavior is deleted, and git history keeps it.
There are no redirect pages, and public page addresses may change until Omnigrex has users.
The upgrade guide holds the generic procedure, and requirements of one release belong in its Release notes.
Decision records keep their rationale, and the plans that a decision record cites stay; the other delivered plans were deleted.

## Rationale
Labelling historical text as historical, as [decision 0031](0031-organize-documentation-around-reader-responsibilities.md) asked, still made every reader and every agent read past it.
Deleting the cited plans as well was rejected, because it would remove the evidence behind the records and require edits in most of them.

## Consequences
This amends decision 0031: the relocation index of the former operator guide is gone, and historical material is no longer indexed for readers.
Links from outside the repository to deleted or renamed pages break.
From the first release with users on, an incompatible change needs upgrade instructions in its Release notes, and moving a page needs a redirect or a deliberate choice against one.

## Links
- [Plan of the cleanup](../plans/2026-12-27-current-behavior-documentation.md)
- [Website publication](0060-publish-one-astro-website-with-starlight-documentation.md)
