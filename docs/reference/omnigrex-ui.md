# What the Omnigrex UI shows

[Reference](README.md) · [How to use the UI](../users/omnigrex-ui.md) · [How to run it](../operators/omnigrex-ui.md)

This page has the exact rules behind the pages of the UI.
[Acting in Omnigrex itself](acting-in-omnigrex.md) has those of what people can do there.

| Page | Address | What it shows |
| --- | --- | --- |
| Home | `/` | The Work Items of all repositories: those that need a person, those that run, and on request the others |
| Work Item | `/work-items/W-12` for W-12 | Its state, its latest Stages, description, timeline, Change Proposal, last CI outcome, plan revisions, and tokens and cost by Stage |
| Plan revision | `/work-items/W-12?plan=P1` for P1 of W-12 | The whole plan, when it was written, and whether it was published |
| Usage | `/usage` | The estimated cost in all, and that of every repository and Work Item, with their token counts on request |
| New Work Item | `/work-items/new` | The form for a new Work Item |

The timeline holds what people and agents said, the starts and ends of the Attempts, and one entry for each run of a Stage.
That entry has the last outcome of the run, how long it took, and everything that the agent reported in it.
It says "no outcome" when the run ended without one, also when the agent asked a question before and declared nothing after it.
The API does not tell which outcome only asked, so when a person answered or instructed the agent before it declared that it needs input, that outcome can stand there instead.
When an agent was blocked, the Human Handoff repeats its report, and the timeline shows that report only once, in the entry of the Stage.
Any other Human Handoff tells its details itself.
The address `/work-items/W-12#actions` leads to what a person can do, which is the panel while the Work Item needs a person.
The address `/work-items/W-12#R1` leads to the question round R1 in the timeline.

The navigation of every page counts the Work Items that wait for a person beside "Home".
It counts all entries of [the inbox](#needs-you-the-inbox), whatever filters Home has.
When Omnigrex cannot count them, the last number stays, if there was one, and the page tries again by itself with growing pauses.

## Home

| Part | What it lists | Order |
| --- | --- | --- |
| Needs you | The [inbox](#needs-you-the-inbox) | The one that waits longest first |
| Running | The active Work Items that are not in the inbox, with Stage, Change Proposal, and the start of the Attempt | The newest first |
| Other Work Items | The Work Items in one state: closed, completed, cancelled, dormant, or not started | By the number of the reference, the newest or the oldest first, or by title |

"Running" waits for the inbox, because only this tells which active Work Items need nobody.
While the last read of the inbox failed, "Running" shows every active Work Item with its state, except those that "Needs you" still shows.

The address of Home keeps what a person chose:

| Parameter | What it does |
| --- | --- |
| `repository`, `workflow` | Shows only the Work Items of this repository or Workflow, in all three parts |
| `involving_me=true` | Shows under "Needs you" only what involves the person |
| `state` | Opens "Other Work Items" with this state: `closed`, `completed`, `cancelled`, `dormant`, or `not_started` |
| `order` | Their order, `oldest` or `title`; without it the newest comes first |

## Needs you: the inbox

The inbox holds the Work Items that wait for input, are in Human Handoff, are idle, or are completed with a Change Proposal that is still open.
Home shows it under "Needs you", where each entry says what it needs.
The filter "Only involving me" shows those that the person created or acted on in Omnigrex; it knows nothing of what they did on GitHub.

The inbox reads nothing from GitHub: whether a Change Proposal is still open comes from the events of the pull request.
So an entry can be wrong when GitHub's event is lost or late:

- A completed Work Item stays in the inbox after its pull request was merged or closed when that event was lost.
  Close the Work Item to take it out.
- A completed Work Item is missing when the event of the reopening of its pull request was lost, or an older closing arrived after it, until work on the Work Item goes on with that pull request.
- It is missing, too, when Omnigrex recorded no open pull request for it: when the pull request was reopened while an agent worked whose outcome did not verify it, or when an agent opened one and ended with an outcome of the kind `done`.

## Tokens and cost

The cost is an estimate in US dollars at the list prices that Pi knows, and not what is paid with a subscription.
A model without a price has tokens and no cost.
The page "Usage" adds up the exact costs of the repositories and rounds only the sum, so it can differ by some cents from the sum of the rounded amounts.
The figures stay empty with an Agent Image that does not [report usage](../operators/omnigrex-ui.md#usage-and-cost).

Omnigrex stores no more than 10,000 calls and 20 different models of a Turn, and gives up those that the database does not take in time.
Calls can therefore be missing from the figures, and the log then says so.
Omnigrex keeps the figures forever, also after the retention removed the Agent Session.

## Texts and credentials

Every text in the UI has `[REDACTED]` in place of a credential of the deployment, as the comments on a Linked Issue do.
The database keeps what people wrote, and the questions, the summary, and the output of an agent, with such a credential in them, but the messages and Reviews of agents without it.

The UI shows HTML in a Markdown text as text and an image as a link, and loads nothing from other sites.

## What Omnigrex keeps about people

Omnigrex stores the user, the name, and the email address of everyone who opened the UI, and takes over a name or an address that changed.
It writes none of them to its logs or telemetry, and the traces of the UI hold neither the address nor any header of a request.

## Live updates

Home, the page of a Work Item, and the count in the navigation follow what changes, whoever changed it, within a few seconds.
Home and the page of a Work Item also show the tool that each running agent called last, whether it runs, succeeded, or failed, and the steps that the Turn used of its budget.
What an agent ran with the tool, what the tool returned, and what the agent says while it works are not shown.

| What | When an open page reads it again |
| --- | --- |
| The page of a Work Item | After a change, at most every 2 seconds |
| Home, the count in the navigation | After a change, at most every 3 seconds |
| Usage, which adds up every call that there ever was | At most every 30 seconds, and when its tab is shown again |
| What a person can do, which asks GitHub | When a Stage or an Attempt started or ended, the state changed, somebody gave a Review or ran an action, after the merge, when the person did something, or when the tab is shown again |

Each model call that is stored is a change, so the cost and the tokens grow while an agent works; its last calls can appear a few seconds after it ended.
Until what a person can do was read again after the Work Item changed, the page sends no action and no Review, and keeps what the person writes.
While the page of a Work Item cannot be read again, what a person can do there is not read either, and follows once the page is back.
When what a person can do is out of date for another reason, such as a new commit, Omnigrex refuses the action and says why.

### Reviews and new commits

A Review is of the commit that the page showed when the person began it, so after a new commit Omnigrex refuses it.
After a refusal for any reason, the page reads the Change Proposal again.
When that is at another commit, the dialog says so and the button to submit the Review names it; only this button takes the new commit, and the text and the comments on lines stay.
Until the page knows the new commit, the button stays as it was, and Omnigrex refuses the next click again.

When a write got no answer and the person repeats it, the page sends it as the same one, also after it updated itself, so nothing is done twice.

### What is read from GitHub

Workflow Definitions, Agent Profiles, and the lists of their files at a commit are read from GitHub once and then kept in at most 16 MiB of memory.
Whether Omnigrex still has access, the head of the default branch, the Change Proposal, and its checks are read each time.

### The event stream

An open page has one event stream, `GET /api/events`, which names the Work Items that changed; the page then reads them again.
When a page opens, it reads what it shows at once, and once more when its stream is there, so it misses nothing that changed in between.

- **Connections.**
  Each visible window or tab holds one connection for its stream; a tab that is not visible closes it, and reads once when it is shown again.
  A browser opens at most six connections to one host over HTTP/1.1, so with six or more visible windows the pages would wait for each other; a proxy that serves the UI over HTTP/2 or HTTP/3 has no such limit.
- **Silence.**
  The stream sends a line at least every 15 seconds, also when nothing happens, so a proxy may cut connections that are silent for longer, but not sooner.
- **Disconnects.**
  Omnigrex disconnects a reader that takes nothing for 10 seconds, and ends every stream when it stops.
  A page whose stream ends, or cannot be opened, works on, tries again after a second at first and after about a minute in the end, and reads everything again once the stream is there; after 30 seconds without one it says that it does not update by itself now.
  A plan revision and the form for a new Work Item do not say so, because their contents never update by themselves.
- **Sign-in.**
  Omnigrex checks who a person is when the stream opens, so an open stream stays open after their sign-in ended, until it breaks off.
  It names Work Items, Stages, and tools, and no text.

## The API

The API under `/api` serves the UI, follows [its OpenAPI contract](../../api/openapi.yaml), and is unstable: it can change with every release.
