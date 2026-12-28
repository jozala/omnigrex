# Redesign of the Omnigrex UI

## Document status

**Status: delivered on `main` through slices D1 to D6 and qualified there at 36ddf987 on 2026-12-28.**
Mariusz authorized the implementation on 2026-12-28.
The slices were merged as D1 (#394), D2 (#389), D3 (#402), D4 (#403), D5 (#413), and D6 (#415).
CI passed on every pull request and on `main` at 36ddf987, with the browser suites, the scenarios on PostgreSQL, the tests on microVMs, and the deployment smoke tests for Docker and microVMs.
On macOS, `mise run test-ui-browser`, `mise run docs-check`, the scenarios on PostgreSQL, and the builds of both orchestrator images passed at 36ddf987.
`mise run check` and `mise run test-integration` failed there only in tests of `internal/runtime`, `internal/workspace`, and `internal/store` that do not pass on that host at 06861405 either, before the redesign.
Mariusz reviews New Work Item and Usage in the running application (RD-13).
Mariusz settled the design on 2026-12-27 in a conversation and in comments on a design canvas, and amended it on 2026-12-28 with RD-14 to RD-16; section 2 records what he said, and this document cites it as "(RD-3)".
The [design record of the UI](native-work-items-and-ui-design-record.md) stays in force, cited as "(UI-Q12)", except where section 2 changes it.
Releases and deployments are not authorized.

## 1. Context and scope

The UI does what [M9](m9-omnigrex-ui.md) asked for, but it is hard to read.
On the page of W-1, a Work Item of the real installation, at a width of 1440 pixels:

- The timeline began 1,812 pixels down a page of 3,876, below a form that could not be used and an empty Review form of 609 pixels.
- The report of the blocked agent stood there twice, and would have stood in "What you can do" as well while the work was in Human Handoff.
- "Running", "ci", and "A Stage runs or is queued" did not say that Omnigrex waited for checks.
- Sections, boxes, and buttons looked alike, so nothing showed what matters.

This plan redesigns every page and gives the UI a small design system, so that later pages reuse it.
It adds one thing to the REST API (section 3.4) and changes nothing of what people can do.

## 2. Approved record

"Answer" quotes Mariusz verbatim; "Clause" states what it settles.

| ID | Answer | Clause |
| --- | --- | --- |
| RD-1 | "I'd like to use something like shadcn and prepare some light version of the design system for Omnigrex UI. That will allow easier development and keep the duplication low." | The UI uses shadcn/ui, and a light design system lives in the repository. |
| RD-2 | "It is not only about redesigning work item but the whole UI - possibly without redesigning the API if feasible." | Every page is redesigned, and the API changes only where the design cannot do without. |
| RD-3 | "I think Inbox will be pretty useful, because it's a place where I need to look for what's really waiting for me now. However, the suggestion of merging it with the overview seems reasonable." and "let's try that approach" | One page, Home, shows what needs a person first, and then the other Work Items. This changes UI-Q22 and UI-Q23. |
| RD-4 | "I'm fine with collapsing agents reports for now." | The timeline shortens the reports of finished Stages, and a click shows all of one. |
| RD-5 | "oldest first as you suggest" | The timeline stays oldest first, with a link to the latest entry. |
| RD-6 | "I prefer style A" | The calm style of the canvas: little colour, and only where something needs attention. |
| RD-7 | "as a list A" | What needs a person is a list, and not cards. |
| RD-8 | "I like this element, because I know where in the process I am." | The page of a Work Item shows the Stages so far as a strip, with the current one marked. |
| RD-9 | "Is this for filtering both "needs you" and "work items"? Why it isn't like this for calm option? Should it be?" | The filters stand at the top of Home and count for both lists. |
| RD-10 | "Add icon so it is clear that it opens external page and it is not an action on Omnigrex UI.", and "yes" to the same for smaller links | Every link that leaves Omnigrex has the same icon. |
| RD-11 | "I like this element here more, than on the calm option. Can you make it similar there?" | The sidebar shows the person with a round initial and the name. |
| RD-12 | "I choose option 1." | A Work Item that waits for a free agent stays in the list "Running", with that reason and a grey icon. |
| RD-13 | "yes" to the four points proposed for the plan | A long strip shows the latest four steps, two on a phone, and links to the earlier ones; one API addition tells what a Stage waits for; dark mode stays; New Work Item and Usage follow the design system without a drawing of their own, and Mariusz reviews them in the running application. |
| RD-14 | On the page of a Work Item whose planner worked: "it doesn't really require anything from human, but it's "what you can do" section suggests otherwise.", and "The "what you can do" section is a problem and solution you've described is fine." | Without a "Needs you" panel a person has to do nothing. While an agent works or a Stage waits, the page says "Nothing needs you now.", shows no open form of an action, and keeps the possible actions as small buttons in the side column. |
| RD-15 | On the same page after planning: it "is waiting for me to choose between implement and replan, but it isn't clear. Will that be improved?", and "yes, add the panel to the plan" | An idle Work Item shows the "Needs you" panel with the choice how to go on: what the agent finished, a link to its plan, and each possible action of the Workflow with its description, its own button, and an optional note. No action is marked as the usual one. On Home its button says "Choose". |
| RD-16 | On the page of W-1, completed with an open Change Proposal: "make sure we have a good plan for this case" | The "Needs you" panel says that the merge is what is left, what the last Stage reported, how the last CI ended, and what becomes of the Work Item after the merge. It leads to the Change Proposal, and offers to ask for changes instead. |

The [canvas](https://claude.ai/artifact/4zgXnvVqctLRCjV9KornNx) is private to Mariusz, so section 3 describes everything that the implementation needs from it.
Row A is the approved style; row B was not chosen.

## 3. Design

### 3.1 Design system

It has three layers, and a page uses the highest one that fits.

1. **Theme**: colours, type sizes, spacing, and corner radii as CSS variables of Tailwind, in one file, with one set for light and one for dark.
   A component names a meaning, such as `attention`, and never a colour value.
2. **Basic components** in `ui/src/components/ui/`: the shadcn/ui components that a page needs, on Base UI, copied into the repository and changed where the theme asks for it.
   Start with button, badge, input, textarea, native select, checkbox, table, dialog, and sheet, and add another one only with its first use.
3. **Omnigrex components** in `ui/src/components/`:

| Component | Shows |
| --- | --- |
| `AppShell` | Sidebar with Home and its count, Usage, New Work Item, and the person; a top bar with a menu on a phone |
| `StateMark` | A state of a Work Item, always as an icon with words |
| `OutcomeMark` | The outcome of a Stage, always as an icon with words |
| `StageStrip` | The Stages so far (RD-8, RD-13) |
| `NeedsYou` | What a person has to do, as a row on Home and as the panel of a Work Item |
| `Disclosure` | A name with the beginning of its contents, such as the report of an agent, until a person opens it |
| `ExternalLink` | A link that leaves Omnigrex, with its icon (RD-10) |

A filled blue button does something, such as "Send answer", and a form has at most one; a white button leads somewhere or does something of less weight.
A colour never tells something alone, text has a contrast of at least 4.5 to 1 in both modes, and a control on a phone is at least 44 pixels high.
The font is Inter, served by Omnigrex, because the Content Security Policy allows no other origin.
`docs/contributors/ui-design-system.md` says on one page which component is for what and how to add one.

### 3.2 Home

Home is at `/` and replaces the overview and the inbox; `/inbox` goes.

- **Filters** for repository and Workflow at the top count for both lists, and stay in the address (RD-9).
  "Only involving me" stays (UI-Q22) as a checkbox beside the heading "Needs you", and narrows that list alone, because the API knows it only there.
- **Needs you** lists the entries of `GET /api/inbox`, the longest wait first: state, reference, title, what is asked in at most two lines, how long it waits, and one button.
  "Answer" and "Resume" lead to the form on the page of the Work Item, so nothing starts from Home by one click.
  All of these buttons are white, because each of them only leads somewhere.
  "Choose" leads to the choice on the page of an idle Work Item (RD-15).
  "Open Pull Request #377" leads to the Code Host.
  "Open" leads to the page of a Work Item whose Change Proposal was merged, because only closing is left (section 3.3).
- **Running** lists the active Work Items that are not under "Needs you": title, reference and repository, Stage with what the agent does or what the Stage waits for, Change Proposal, and start.
- **Other Work Items** opens on request and shows one state at a time, such as closed, completed, or not started (UI-Q29), because the API lists one state per request.
  It can be ordered by newest, oldest, or title, which the UI does itself; the filters at the top count here, too.
- The count beside Home in the sidebar is that of all entries that need a person, whatever the filters are, so a filter never hides that something waits.
- On a phone "Running" is a list instead of a table, and the filters are behind one button.

### 3.3 Page of a Work Item

- **Header**: title, state, one sentence that says what goes on, such as "Waiting for CI, 4 min", and the Stage strip.
  It names no Pull Request, because the API does not tell whose checks a Stage waits for: those of the Change Proposal, of the Side Pull Request with a plan, or of the default branch.
  The sentence ends with "Nothing needs you now." while the Work Item is running, whether an agent works or a Stage waits, and while an answered question round waits for its agent (RD-14).
- **Needs you**, only when a person has to act: the open question round with its form, or the Human Handoff with the whole report, the note, and Resume.
  Its heading says what to do, such as "Answer the developer", "Choose how to go on", or "Merge Pull Request #382".
  While the Work Item is idle, it offers the choice how to go on (RD-15):
  - It says which Stage finished, with its agent if it has one, and what was reported, if anything, shortened like in the timeline.
    When that outcome wrote a plan revision, "Read the plan" leads to the page of the revision, because not every Workflow puts its plan into the description.
  - Each declared action that is possible stands there with its name, its description, and its own button, in the order of the API.
    The buttons look the same, because Omnigrex does not know which action a person usually takes.
    "Add a note" opens the text field of an action whose text is optional; a required text has its field open.
    A warning or note of the API stands beside the button before the click, such as that the Stage used up its runs and the action stops the work.
  - These actions are not repeated in the side column.
  - When no declared action is possible now, the panel says so with the reasons of the API.
    It offers "Give a Review" when a Review would do something, which is when `review_starts` has a verdict without a `reason`.
    It names Close only when the Workflow declares no action and no Review would do anything.
    While the actions load, or when they could not be read, it says that instead.
  - A milestone that waits for its slices shows the panel, too, although nobody has to act (decision 0119), because the API does not tell the two apart.

  After a completed Attempt with an open Change Proposal, which the page knows by `after_merge`, it says that the merge is left (RD-16):
  - It shows what the last Stage reported, shortened like in the timeline, how the last CI ended, if any did, and, from `after_merge`, whether Omnigrex then closes the Work Item or it stays open.
    It does not say that the Change Proposal can be merged, because only the Code Host knows that.
  - "Open Pull Request #382", with the icon of an external link, leads to the Code Host, where a person merges.
  - "Ask for changes" opens the Review dialog with that verdict chosen, and changes nothing else in a draft.
    The dialog says which Stage the Review starts, with a warning or note of the API, or why it starts none.
    When no Review can be given now, the button is disabled with the reason, which is a text of the UI when the API gives none.
  - Resume, Close, and "Start a Workflow" are in the side column, because they are not the usual way on.

  Once the Change Proposal was merged, no agent goes on, so in every state that still needs a person the panel says that and names Close, in place of an answer, a choice, or Resume, and the button on Home says "Open".
  An action that is still possible then, such as one that publishes a plan, stands in the side column.
- **Description**, collapsed to its first line once a Workflow was started, and open before.
- **Timeline**, grouped by Attempt, oldest first, with "Jump to latest".
  Each run of a Stage is one row with its outcome and duration, in place of an entry for its start, its end, and its outcome.
  The report of a finished Stage shows its first two lines (RD-4); what people wrote is never shortened.
  A row opens by itself when the address names it.
- **Comment box** below the timeline; "Send instruction" is there only while an agent takes one, and otherwise a sentence says why not.
- **Side column**: repository, Workflow, Change Proposal, last CI, Issue, plan revisions, usage, and the start of the work, and below them the actions.
  A possible action is a small button there; one that takes a text opens its field on a click, and a warning or note of the API stands beside it (RD-14).
  Close still asks first while an Attempt is active.
  A declared action that is not possible now stays visible with its reason (UI-Q12).
  "Start a Workflow" is there only when one can start.
  "Give a Review" opens the form in a dialog, which keeps a draft when it is closed.
- On a phone the side column comes last, after what needs a person and the timeline.

A Human Handoff entry repeats the report of the agent in its text.
The timeline leaves that text out when it ends with the report of the outcome before it, and shows it otherwise, such as for a failure that no agent reported.
Omnigrex cuts that text after 4,000 characters and ends it with "...", so it may end within the report; it repeats the report then, too, and is left out.

### 3.4 What a Stage waits for

`WorkItem` in `api/openapi.yaml` gains an optional `stage_waits`:

| Member | Value |
| --- | --- |
| `for` | `checks` when the active Stage waits for checks of the Code Host, `free_agent` when its Agent Turn is queued because all agents are busy |
| `since` | When the active Stage started, absent when that was not recorded |

A Stage waits for checks when it is a CI gate (`github_checks`), or when it publishes a plan with `merge` (`repository_publish`), because it then waits for the required checks of its Side Pull Request.
That holds for the whole Stage, also while it writes the plan or GitHub computes the mergeability.
A `github_merge` Stage and one that publishes without `merge` have no `stage_waits`.
`stage_waits` is absent for anything else, also when an agent works, and in a Human Handoff.
The UI then shows the Stage and what the event stream tells about its agent, as today.
A Turn that leaves the queue has to be told on the event stream, because the UI reads the Work Item again only then, and an agent can take minutes from there to its first action.
A Turn that Omnigrex holds back for its next try after a failure of the infrastructure does not wait for a free agent, so it has no `stage_waits`; once its next try is in the queue, it waits like any other.

### 3.5 New Work Item, Usage, and plan revisions

New Work Item asks for title and description first, and then for repository, Workflow, and Issue in one compact group.
Usage starts with the total estimated cost, then repositories and Work Items, and shows the token counts on request.
A plan revision keeps its own page, in the new layout.

### 3.6 Differences from the canvas

- The canvas says "Pull Request" as a label.
  The UI says "Change Proposal" there and takes names such as "Pull Request #382" from the API, because neither may use the terms of GitHub themselves (M9, section 2.2).
- Plan revisions, usage, and the last CI are not drawn, but stay.

## 4. Facts the design relies on

- `GET /api/inbox` returns what each Work Item needs, in the order of the longest wait, and `GET /api/work-items` the active ones; the UI already filters repository and Workflow itself.
- The timeline of `GET /api/work-items/{reference}` holds the start and end of every Stage and Attempt with times, so strip, rows, and durations need nothing new.
- `started_at` is the start of the latest Attempt, and no list tells since when a Stage runs.
- The state `running` also covers a queued Stage; `OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT` is 2 by default, and a further Turn stays `QUEUED` in `agent_turns`.
- `repository.Activation.Checks` tells a Stage that the provider evaluates from one that runs an agent, and only the Stage in the Attempt's Definition tells whether it waits for checks: one that merges the Change Proposal is evaluated, too, but waits for none, and one that publishes a plan waits for them only with `merge`.
- The event stream knows a running Turn from its prompt on, and claiming a Turn is no write of the ports that `repository.Announcing` watches.
- `internal/ui/content-security-policy.txt` allows only own origins, so inline `<style>` elements are blocked, and the browser suite runs under this policy.
  Base UI documents a `CSPProvider` that leaves such elements out.
- `ui/.npmrc` disables install scripts, and both orchestrator images build the UI.
- A unit test requires every package of the built UI in `THIRD_PARTY_NOTICES.md`.
- `ui/src/style.css` has rules for elements, such as `button`, outside of any cascade layer, and these win over every Tailwind class.
- About 190 browser tests find things mostly by role and text; those of the inbox and the overview name pages that go.

## 5. Delivery

### 5.1 Slices

| Slice | Capability | Clauses | Depends on | Acceptance scenarios | Size |
| --- | --- | --- | --- | --- | --- |
| D1 Design system and navigation | Tailwind, theme, first components, sidebar and top bar, contributor page | RD-1, RD-6, RD-10, RD-11, RD-13 | #382 merged | `no-policy-violation-on-any-page`, `navigation-works-on-a-phone`, `count-shows-all-that-waits`, `images-build-the-ui` | M |
| D2 What a Stage waits for | `stage_waits` in the API | RD-12, RD-13 | none | `waiting-for-checks-told`, `third-turn-waits-for-free-agent`, `claimed-turn-updates-open-page`, `retry-is-not-a-free-agent` (while Omnigrex holds it back) | M |
| D3 Home | One page for the overview and the inbox | RD-3, RD-7, RD-9, RD-12, RD-15 | D1, D2 | `needs-you-longest-wait-first`, `filters-count-for-both-lists`, `filter-does-not-hide-the-count`, `work-item-stands-in-one-list`, `other-states-reachable`, `choice-leads-to-its-page` | M |
| D4 Reading a Work Item | Header, strip, timeline, description, side column | RD-4, RD-5, RD-8, RD-13, RD-14 | D1, D2 | `strip-shows-latest-steps`, `report-opens-on-click`, `address-opens-its-entry`, `handoff-report-stands-once`, `handoff-without-report-tells-why`, `working-agent-needs-nothing` | L |
| D5 Acting on a Work Item | "Needs you" panel, answers, actions, Review dialog, comment box | RD-2, RD-7, RD-14, RD-15, RD-16 | D4 | `handoff-resumed-from-panel`, `round-answered-from-panel`, `review-draft-survives-closing`, `inadmissible-action-shows-reason`, `choice-made-from-panel`, `choice-warns-before-the-click`, `plan-reachable-from-choice`, `actions-stay-closed-while-an-agent-works`, `merge-is-what-is-left`, `changes-asked-from-panel`, `no-possible-action-tells-why`, `merged-work-needs-only-closing` | L |
| D6 Other pages and guides | New Work Item, Usage, plan revision, user guides, removal of the old stylesheet | RD-2, RD-13 | D3, D5 | `work-item-created-from-new-form`, `usage-shows-total-first`, `no-old-stylesheet-left` | M |

`working-agent-needs-nothing` of D4 covers the header, and `actions-stay-closed-while-an-agent-works` of D5 the actions.
"Choose", "Answer", and "Resume" on Home lead to `#actions` on the page of the Work Item, which is the address of the panel.
The address of a question round, such as `#R1`, leads to the round in the timeline.

D1 begins with a check of the risks before anything is built on them: the dialog, the sheet, and the select under the Content Security Policy, and the build in both images without install scripts.
If Base UI fails there, the native `<dialog>` that the UI uses today takes its place, and the rest of the plan stands.

Until D6, the old stylesheet sits in a cascade layer between Tailwind's base and its utilities, and each slice removes the rules of the pages that it moves.
The pages look mixed meanwhile, which is acceptable because no installation follows `main` by itself.

### 5.2 Process

Each slice is a branch from `main` with a draft pull request, with tests first and an independent review against section 2.
`mise run check` and `mise run test-ui-browser` run for every slice, and `mise run test-integration` for D2.
A pull request that changes a page shows it in light and dark, at 1440 and at 390 pixels.
A browser test changes only where the design moves or renames what it looks for, and never loses what it proves.
A slice updates the user guides for the pages that it changes, since they describe only current behavior.

## 6. Decision records

- [0118: Build the UI from a design system on shadcn/ui](../decisions/0118-build-the-ui-from-a-design-system-on-shadcn.md): RD-1, RD-2, RD-6.
- [0119: Show what needs a person on Home](../decisions/0119-show-what-needs-a-person-on-home.md): RD-3, RD-7, RD-9, RD-12.

## 7. Out of scope

- The Stages that are still to come: a Workflow can loop, so the UI could only guess them.
- What an agent said and ran, which is [Issue 330](https://github.com/jozala/omnigrex/issues/330).
- Keyboard shortcuts, search, notifications, and a choice between light and dark in the UI, which follows the system.
- Navigation without loading the application again.
- A gallery of the components, such as Storybook.
- The Agent Image that reports usage in production, without which the page Usage stays empty.
