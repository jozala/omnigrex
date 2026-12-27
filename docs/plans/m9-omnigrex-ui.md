# Milestone M9: the Omnigrex UI

## Document status

**Status: delivered on the integration branch `native-work-items` and qualified there at 41d5dbf8 on 2026-12-27; merged to `main` together with M8 in #363 on 2026-12-27 (UI-Q54).**
Implementation was authorized on 2026-12-24.
The slices were merged as U1 (#347), U2 (#348), U3 (#350), U4 (#349), U5 (#351), U6 (#353), U7 (#352), and U8 (#354).
The qualification brought five corrections: a request for changes starts the Developer in the shipped Workflows (#355), a write finishes after the person leaves the page (#356), agents read why Omnigrex refused a call (#357), an earlier publication counts until an outcome reported it (#358), and recording a workspace capture locks in the same order as everything else (#360).
CI passed on every pull request, and the last one had the same tree as 41d5dbf8.
On a Linux/amd64 host with KVM, `mise run check`, `mise run test-integration`, `mise run test-microsandbox`, the Pi integration, workflow, recovery, and bundle requalification gates, `mise run test-pi-upgrade` in bundle mode, and `mise run test-compose` passed at 41d5dbf8.
An earlier run at cba86646 failed in the Pi workflow gate through a deadlock between a publication and the heartbeat of its Turn, which #360 corrected.
On macOS, the lint, documentation, website, and UI gates, the browser suite, and the Go tests that need no Docker passed at 41d5dbf8, except those of `internal/workspace`, which fail there without M9 too.
A trial installation with an empty database, a private repository, two GitHub Apps, and a live provider took five Work Items from GitHub and from the UI to an approved Change Proposal, and one of them to its merge.
Its last version had the code of 41d5dbf8 except for #360, and it used an agent image built from the branch, because the selected production bundle reports no usage and shows agents no refusal texts yet.
The installation has been removed, and nobody has run the [upgrade](../operators/upgrades.md#upgrade-to-the-release-that-brings-the-ui) on an existing one yet.
The amendments of decisions 0111 and 0112 and of the earlier decisions that they change, and decision 0114, record the choices made during the slices and the trial.
Mariusz settled the design from 2026-12-21 to 2026-12-23 in the [design record](native-work-items-and-ui-design-record.md), which M9 shares with [M8, native Work Items](m8-native-work-items.md); this document cites it as "(UI-Q12)".
The record states every approved clause, and this plan never narrows one.
M9 starts after M8 is qualified, and it is the first version that people use after the current one (UI-Q49).
Releases and deployments are not authorized.
This file is the authoritative copy of the M9 plan.

## 1. Context and scope

After M8, Omnigrex owns Work Items, their conversation, and the operations people act with, but GitHub is still the only place to use them.
M9 adds the UI as the main place to see what agents work on, find what needs a person, answer, and move work forward, with or without the GitHub collaboration integration.

M9 delivers:

- A REST API and a React application, served by the orchestrator on their own listener.
- The overview, the inbox, and the Work Item page.
- Every Human Action, including starting Work Items and reviewing.
- Live updates with what each agent is doing.
- Usage and cost.

It adds tables but needs no new database (UI-Q47).

## 2. Design

### 2.1 Listener and identity

`OMNIGREX_UI_ADDR` starts a listener for the application and the API, and without it neither is served (UI-Q20).
The person comes from the proxy's headers; the names are settings with Authelia's defaults, and a request without the user header is refused, and a person's record is created at first sight (UI-Q19).
`OMNIGREX_UI_SINGLE_USER=<name>` replaces the headers with a fixed person for local use.
Everyone who passes the proxy may do everything on every repository; the guide says so, and says that the listener must not be reachable around the proxy.
Because the proxy usually signs people in with a cookie, the listener refuses cross-origin writes with Go's `http.CrossOriginProtection`.

`OMNIGREX_UI_URL` is the address that mirrored entries link to; without it they carry no link (UI-Q43).

### 2.2 API

`api/openapi.yaml` is the contract, and the TypeScript client is generated from it (UI-Q36).
The handlers use `net/http` and call the core's queries and M8's Human Action operations; they hold no Workflow rules of their own.
A test checks the handlers' responses against the contract.

| Area | Operations |
| --- | --- |
| Context | the current person, repositories, the Workflows of a repository that a person may start |
| Work Items | list with filters, create, read, edit title and description, link or create an Issue |
| Conversation | the timeline, comment, answer, amend, steer, review |
| Actions | the actions with their admissibility, run one, start, resume, close, reopen |
| Observation | usage, and the event stream |

Every write takes an idempotency key.
Neither the API nor the UI names GitHub in its own terms: the provider supplies names and links, such as "Issue #42" or a pull request's URL (goals of the record).

### 2.3 Live updates

One server-sent event stream tells the application which Work Items changed, and the application reads them again.
The same stream carries each running Turn's activity: Stage, current tool and its status, and steps against the budget.
Activity is kept in memory only, so after a restart it reappears with the next agent event.

### 2.4 Application

The application is React with TypeScript and Vite in `ui/`, and the image build embeds its output in the Go binary (UI-Q35).
A Go build without the built application still compiles and serves a page that says how to build it, so Go work needs no Node.
Node is pinned in `mise.toml`, and `mise run check` includes the UI's type check, lint, and tests.

| Page | Content |
| --- | --- |
| Overview | The columns and filters of UI-Q23, active Work Items by default, "not started" as its own filter (UI-Q29) |
| Inbox | The four reasons of UI-Q22 with what is needed, and the "involving me" filter |
| Work Item | Description, state, the timeline merged from conversation and state changes, plan revisions read-only, the pull request's link and last CI outcome, available actions, usage |
| Start | Repository, title, description, an optional Workflow, and whether to create an Issue when the integration is on |
| Usage | Cost and tokens by repository and Work Item |

A question round shows each question with its options as buttons, the recommended one marked, and a text field; one submission sends the round and asks first when questions are unanswered (UI-Q9, Q39).
A Human Handoff shows its cause, the agent's summary, and a resume button with an optional note (UI-Q40).
The inbox, answering, and resuming are built for phones as well (UI-Q45).
Markdown is rendered without raw HTML, because entries come from agents and from people outside the deployment.

### 2.5 Repositories

Omnigrex lists the repositories of the Developer App's installations at startup and follows installation webhooks (UI-Q4).
A repository that is no longer installed keeps its Work Items and is not offered for new ones.

### 2.6 Usage and cost

The runner passes on the usage and cost that Pi records for each finished model call, summaries included.
The orchestrator adds them up per Turn and model and stores them with the Turn, whatever its outcome (UI-Q34) (amended by [decision 0112](../decisions/0112-store-model-usage-per-turn.md): it stores each call and adds them up when somebody reads them).
The UI sums them per Stage, Work Item, and repository, and calls the amount an estimate.

## 3. Facts the design relies on

- `internal/server` serves health checks and the webhook, and `RunHandler` already serves a second listener for the MCP gateway.
- The token and cost fields of Agent Events are declared, and nothing sets them; Pi's Session records usage and cost per model call, and `agent/pi/control-events.mjs` drops them.
- The tool name, its status, and the step budget reach the orchestrator live; the text of messages, commands, and outputs does not (decision 0039).
- No code lists installations or handles installation webhooks.
- The orchestrator image is built from Go only; the website has its own Node build.

## 4. Delivery

### 4.1 Slices

| Slice | Capability | Clauses | Depends on | Acceptance scenarios | Size |
| --- | --- | --- | --- | --- | --- |
| U1 Overview behind the proxy | Listener, identity, contract and generated client, application build and embedding, checks and CI, a list of Work Items | UI-Q19, Q20, Q21, Q23, Q35, Q36 | none | `request-without-identity-refused`, `cross-origin-write-refused`, `overview-lists-active-work-items`, `go-build-works-without-ui-build` | L |
| U2 Work Item page | Timeline, plans, pull request and CI outcome | UI-Q7, Q17, Q23, Q44 | U1 | `timeline-merges-conversation-and-state`, `plan-revision-readable`, `raw-html-is-not-rendered` | M |
| U3 Inbox and answering | Inbox, question rounds, comment, amend, steer | UI-Q9, Q10, Q18, Q22, Q39, Q45 | U2 | `inbox-shows-each-reason`, `round-answered-with-options`, `unanswered-questions-ask-first`, `answer-appears-on-linked-issue` | M |
| U4 Moving work forward | Declared actions, resume with a note, close, reopen, the review form | UI-Q10, Q11, Q12, Q26, Q40, Q45 | U2 | `inadmissible-action-disabled-with-reason`, `handoff-resumed-with-note`, `second-click-shows-first-actor`, `ui-review-starts-fix-stage` | M |
| U5 Starting work | Repository discovery, creating, editing, starting a Workflow, linking or creating an Issue | UI-Q4, Q5, Q15, Q16, Q28, Q29, Q38 | U2 | `installed-repository-offered`, `work-item-started-without-issue`, `work-item-created-not-started`, `ui-born-work-item-gets-issue` | L |
| U6 Live activity | The event stream and what each agent is doing | UI-Q23, Q36 | U2 | `running-tool-shown-live`, `state-change-updates-open-page` | M |
| U7 Usage and cost | Usage from the runner, storage, sums, the usage page | UI-Q23, Q34 | U2 | `turn-usage-stored`, `failed-turn-usage-stored`, `work-item-cost-sums-its-turns` | M |
| U8 Guides and qualification | Operator and user guides, the UI address, doctor, end-to-end runs | UI-Q20, Q43, Q45, Q47 | U3 to U7 | `ui-only-delivery-reaches-merge`, `issue-born-work-continues-in-ui`, `no-link-without-ui-address` | M |

The acceptance harness is the scenario suite with the API as its driver.
A small set of browser tests covers the pages, at phone width for the inbox, answering, and resuming.
U1 and U2 run first and alone; U3 to U7 can then run in parallel, at most four at once; U8 is last.
Hot spots are the contract file and the Work Item page.

### 4.2 Delivery process

M9 follows the process of [M8, section 4.2](m8-native-work-items.md#42-delivery-process), on the same integration branch, which reaches `main` after M9's qualification (UI-Q54).
That qualification includes a deployment with an empty database and real work on GitHub and in the UI.

## 5. Decision records

- [0111: Serve a REST API and the UI from the orchestrator behind an authentication proxy](../decisions/0111-serve-the-ui-behind-an-authentication-proxy.md): UI-Q12, Q19 to Q21, Q35, Q36.
- [0112: Store model usage per Turn](../decisions/0112-store-model-usage-per-turn.md): UI-Q34.

## 6. Out of scope

- What an agent said and ran, live or afterwards, which is [Issue 330](https://github.com/jozala/omnigrex/issues/330).
- Sign-in and permissions in Omnigrex (UI-Q12, Q19).
- A diff viewer, comparing or approving plans, and triage of review findings (goals of the record).
- Cancelling a running activation, and a tree of milestones and their Work Items (goals of the record).
- Notifications outside the UI.
- Uploads (UI-Q44).
- A stable public API (UI-Q36).
