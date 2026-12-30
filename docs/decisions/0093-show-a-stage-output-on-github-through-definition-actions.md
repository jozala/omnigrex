---
status: Accepted; amends 0080 and 0083; later changes noted in the record
date: 2026-12-15
decision-makers: [Mariusz]
---
# Show a Stage output on GitHub through Definition actions

## Context
A plan must be readable where people look for it, and repositories differ: some want it as a comment, some as the Issue description, and some want planning and implementation on separate Issues.
The 2.0 idea asked for this to be configurable, and the phase-two plan had kept Issue description updates out of scope.
Agent text was published only as quoted Markdown, which would turn a whole plan in a description into a quote.
Mariusz settled it in the M6 design review (M6-Q4, Q10, Q11, Q16, Q19, Q20, Q24, and Q26).

## Decision
Omnigrex records each Stage output, and Definition actions decide where it shows on GitHub.
`include_agent_output` shows the output when the declaration has one, and the summary otherwise.
An output renders as Markdown with `/omnigrex` lines escaped and HTML comments stripped; summaries stay quoted.
An output keeps live only the mentions of the Work Item Issue's human participants: the Issue's author, its assignees, and the GitHub Users who commented on it.
Every other mention in an output is broken, and so is every team mention, wherever it stands, code included; summaries keep breaking every mention.
An output is never cut: `complete_stage` rejects one that would exceed GitHub's body limit once rendered under the declared outcome's actions, so the agent shortens it in the same Turn.
`github_comment` shows an output as a comment; `github_issue_description_update` replaces the Issue description without checking for human edits made meanwhile.
`github_issue_create` creates a new Issue with the source title and an optional prefix, the output with a "Planned in #N" line, and configured labels; it links both Issues, is idempotent across retries, and starts no Workflow.
Both new actions may appear wherever `github_comment` may, and publish the summary when a declaration has no output.
A human starts the new Issue's Workflow by adding its binding label, and Definition validation rejects a binding label in any label action.
A Work Item never moves to another Issue, and the source Issue stays open.
M6 ships `planned-development.yaml` and `planning.yaml` and keeps `development.yaml` unchanged.

## Rationale
Separating the record from its presentation keeps the plan authoritative in Omnigrex while each repository chooses where it shows.
Quoting a whole plan would make it unreadable, and stripping HTML comments blocks marker forgery without escaping every `<`.
Breaking mentions in text while keeping code exact depended on parsing Markdown as GitHub does, and each review of the first implementation found another mismatch that left a mention live, such as a backtick inside a link taken for a code span.
Breaking every mention but the participants' in passes over the whole output makes safety independent of parsing: injected text cannot ping strangers or trigger other bots, such as `@claude`, `@coderabbitai`, or `@dependabot`, while a plan can still address the people already in the conversation.
Overwriting the description is accepted because the plan replaces the request once it exists.
Rejecting an oversized output while the agent can still shorten it beats cutting it or handing off after the Turn; GitHub's API has no Issue attachments for a file fallback.
A new Issue instead of a moved Work Item keeps Work Item identity fixed, and Omnigrex ignores its own events, so it cannot start a Workflow by labelling.

## Consequences
This amends [decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md), whose agent text was always quoted and truncated visibly, and [decision 0083](0083-own-workflow-states-and-project-them-on-github.md), whose action context and `include_agent_output` carried only the summary.
Once the description is overwritten, the original request survives only in GitHub's edit history, a loss the phase-two plan had named and Mariusz accepted (M6-Q4, Q9).
Auto-starting a Workflow on a created Issue and a `close_source` option are possible later additions.
Publishing an output reads the Issue and its comments to find its participants, while `complete_stage` sizes the output with every mention broken, its largest rendering, so an output that it accepts always fits.
A top-level fenced code block that an output leaves open is closed so the marker after it normally stays hidden; a marker that GitHub still shows is cosmetic, since no safety depends on how GitHub parses the output.

## Amendments
2026-12-15: after reviewing the first implementation (M6 slice P1), Mariusz decided that an output keeps live the mentions of the Issue's human participants and breaks every other mention wherever it stands, instead of breaking the mentions that a Markdown parser finds outside code.
2026-12-15: after reviewing slice P4, Mariusz decided that `development.yaml` stays behaviorally unchanged except that the instructions of its `development`, `ci_fix`, `review`, and `review_fix` Stages name the Issue description as the requirement, also when Omnigrex wrote it, such as a published plan, so a plan is the requirement in later Stages and on a Planned Issue (M6-Q16 as amended); the phase-two parity goldens are unchanged.
2026-12-24: a plan is published on the Work Item, and its Linked Issue follows by mirroring ([decision 0106](0106-own-work-items-in-omnigrex.md); UI-Q29, Q31, Q37).
`work_item_description_update` and `work_item_create` replace `github_issue_description_update` and `github_issue_create`, without an alias.
The first writes a revision of the description as Omnigrex, so what it replaces stays in the Work Item's history, and the second creates a Work Item on which no Workflow runs, which needs no Issue.
Both store what the agent wrote without secrets, or as written with `redact: false`, and the Issue never gets the deployment's credentials.
The rules above for mentions, commands, and HTML comments apply when it is written on the Issue, where a summary in a description is quoted without escaping `&` and `<`, because the description is Markdown for other readers too.
What a description quotes, a summary or a Human Handoff's detail, is made safe by itself already in the Work Item, because the Issue could not tell it from an output, which keeps its participants' mentions: its mentions are broken, and its HTML, comments and tags alike, shows as text, so none can put a mention together or hide what follows the quote.
An output of which nothing would show, such as only an HTML comment, gives way to the summary, as in a comment.
When making a quote safe would hide one of the deployment's credentials from the redaction, the Work Item stores the text without it, also with `redact: false`.
A write that GitHub refuses no longer moves the Work Item to Human Handoff; the failure shows on it.
The created Issue links back with its "Planned in #N" line below the plan, and the Issue it was planned in shows it as a sub-issue, so Omnigrex posts no linking comment.
Because GitHub follows a moment later, a comment that points to the plan may stand on the Issue before the plan does.
2026-12-26: Mariusz decided that a person's request for changes starts `review_fix` in `development.yaml` and `planned-development.yaml`, also after the Attempt completed, through the `review` trigger of [decision 0109](0109-own-reviews-in-omnigrex.md), so `development.yaml` differs from the legacy Workflow there.
Whoever asks for changes then no longer has to resume the work, too, at the cost that each such Review starts agents; a repository that does not want that removes the trigger.
The parity goldens are unchanged, because no person reviews in them.

## Links
[M6 plan](../plans/omnigrex-2.0-m6-planner.md), [decision 0089](0089-declare-state-indicators-in-the-workflow-definition.md).
