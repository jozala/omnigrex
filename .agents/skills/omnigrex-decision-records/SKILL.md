---
name: omnigrex-decision-records
description: Record or review consequential Omnigrex product, engineering, operations, Workflow, and architectural decisions. Use when choosing a non-obvious policy or tradeoff, revisiting an existing decision, or reviewing decision records.
---
# Maintain the decision log

## Decide whether a record is useful

Record a choice when future contributors might reasonably question or reverse it and its rationale is not obvious from the implementation.
Examples include instruction precedence, when a Workflow waits for a human, and deployment compatibility policy.
Routine refactoring, progress updates, test results, and restatements of existing decisions belong in code, issues, or plans instead.

Read `docs/decisions/README.md`, relevant existing records, and applicable ADRs under `docs/adr/` before adding a record.
Read the decision index with plain `grep` (never a script or a `mise` task); do not commit its output:

```sh
(cd docs/decisions && grep '^status:' *.md)
```

Find statuses naming a decision with `(cd docs/decisions && grep '^status:.*0036' *.md)`.
Filter the index when it exceeds the agent's output limit.
Keep one authoritative record per decision; link existing decisions rather than copying them.
Use `CONTEXT.md` terminology.

## Capture the actual decision

Create `docs/decisions/YYYY-MM-DD-short-title.md` using a valid calendar date and a lowercase kebab-case title of at most 40 characters.
Never add a numbered record or rename an existing record; its file name without `.md` is its permanent identifier.
The filename date need not equal the front-matter date if a Pull Request remains open across days.
Refer to dated decisions by their full identifier, including in code comments; several records can share a date.
Plain `0062` means `0062-use-short-conversation-references-and-explicit-assessments`; always name the storage decision `0062-sample-mounted-storage-without-fleet-accounting`.
Use the template below.
Aim for 150-400 words, omit empty optional sections, and keep each full sentence on one physical line.
Explain credible alternatives and why they were rejected rather than transcribing the discussion.
Name actual decision makers and link available evidence; never invent approval or consensus.
Use `Proposed` for an unsettled choice and `Accepted` for an established decision within the decision maker's authority.
Accepted does not mean implemented; link the Work Item or plan for delivery status.
Do not turn routine implementation choices into a new human-approval requirement.

```markdown
---
status: Proposed; amends FULL-IDENTIFIER
date: YYYY-MM-DD
decision-makers: [Actual decision maker]
---
# Short statement of the decision

## Context
What question needed an answer, and which constraints mattered?

## Decision
What option was chosen or is proposed?

## Rationale
Why this option rather than the credible alternatives?

## Consequences
What benefits, tradeoffs, and follow-up obligations result?

## Links
Related Work Item, plan, PR, or earlier decision.
```

Keep the full status on one unquoted front-matter line starting with `Proposed`, `Accepted`, `Rejected`, or `Superseded`.
Remove the template's amendment clause when it does not apply; otherwise use the exact earlier identifier.
Do not use multiline values, Markdown links, `: `, or ` #` in the status, or carriage returns in the file.
For an amendment or reversal, write a new record and name the older record in its status, for example `Accepted; amends 0036` or `Accepted; supersedes 0036`.
Also update the older record's status to name the new full identifier, for example `Accepted; amended by 0091; amended by YYYY-MM-DD-short-title`, preserving existing wording and relationships.
For a reversal, mark the earlier record `Superseded` and name its replacement.
Both records must name each other whenever a dated decision is involved; do not add missing back-references between historical numbered records.
Conflicts between Pull Requests changing the same older record are accepted because the older record must show its amendments.
A reference to a record in another unmerged Pull Request fails validation until that record is merged and the branch updated.
Preserve the earlier rationale instead of rewriting history.
Use `Rejected` for a considered proposal that was not adopted and include a revisit condition only when it adds useful information.

## Review

Check that the outcome follows from the stated constraints, alternatives are represented fairly, and links and status agree.
Identify missing or conflicting decisions with concrete consequences, not a blanket demand for more documentation.
A Reviewer uses this procedure to assess records and report findings; it does not grant file-editing authority.
