# The Omnigrex UI

[User guide](README.md) · [Documentation hub](../README.md)

This page says what you find where.
[Your first Work Item](first-work-item.md) leads you through the UI once.

Everybody who can sign in may do everything here, whatever their role on GitHub is, and the timeline names who did it.

## Find your way

The navigation stands at the left of every page:

- **New Work Item** opens the form for [new work](first-work-item.md#1-create-the-work-item).
- **Home** shows [what needs you, what runs, and the other Work Items](#home).
  The number beside it says how many Work Items wait for a person, whatever the page shows.
  There is no number when none waits, or when Omnigrex could not count them yet; when a later count fails, the last number stays.
- **Usage** shows [tokens and cost](#usage-and-cost).

Your name at its end says as whom you are signed in.
On a phone, the button **Menu** at the top opens the navigation, and the plus beside it opens the form for new work.

A link with the icon of an arrow that leaves a box leads out of Omnigrex, such as to GitHub, and opens in a new tab.
A link to Omnigrex in a text that a person or an agent wrote opens in a new tab, too, so you keep what you are writing.

## Home

Home shows the Work Items of all repositories in three parts: **Needs you**, **Running**, and **Other Work Items**.
A Work Item that needs a person is not under **Running**.

Choose a **Repository** or a **Workflow** to see only theirs, in all three parts; on a phone, **Filter** opens these choices.
**Reset filters** shows all of them again.
Whoever uses a screen reader hears after each choice how many Work Items the parts show.
The number in the navigation counts everything that waits, also while a filter hides some of it.
The address of the page keeps what you choose on Home, so you can bookmark it, send it to somebody, or go back with the browser.

### Needs you

This part lists every Work Item that needs a person, the one that waits longest first:

- an agent asked a question,
- the work is in Human Handoff,
- the Workflow is idle, or
- the work is completed and its Pull Request is still open.

A Work Item that a Workflow keeps open [after the merge](workflow-and-labels.md#after-a-merge) can stay there until you close it.
Each entry says for how long it waits and what it needs, in two lines at most, and its button leads to the place where you do it: **Answer**, **Choose**, **Resume**, **Open** after the merge, or the Pull Request to merge.
The button itself changes nothing.
**Only involving me** leaves those that you created or acted on in the UI; it does not know what you did on GitHub.
Omnigrex sends no messages, so look at Home now and then.

### A milestone under "Needs you"

A [milestone](../repository-owners/deliver-a-milestone.md) is also idle while it waits for its slices, so it stands under **Needs you** although nobody has to do anything.
Its entry then shows what the Dispatcher said last, such as which slices it started, and not a new plan.
You need neither `dispatch` nor `redesign` in that case: the milestone goes on by itself when a slice finishes, stops, or asks.
There is one exception: after a `redesign`, the new plan waits for your `dispatch`, also when an update of the Dispatcher came later and stands in the entry.
Look at the slices instead: one that needs you has an entry of its own.

### Running

This part lists the Work Items that go on without you, each with its Stage, its Change Proposal, and when its Attempt started.
While an agent works, you also see the tool that it used last and how many steps it used of its budget.
The entry also says when the Stage waits for the checks of the Pull Request or for a free agent, and when somebody just answered the question of its agent.

### Other Work Items

Open this part to see the Work Items that are neither active nor in Human Handoff, and choose their **State** and their order.
It starts with the closed ones, the newest first.
A completed Work Item whose Pull Request is still open stands here and under **Needs you**.

### The states

| State | What it means | Where Home shows it |
| --- | --- | --- |
| Running | A Stage runs or is about to run | Running |
| Waiting for input | An agent asked a question and waits for the answer | Needs you, and Running once somebody answered it |
| Idle | Nothing runs: the Workflow waits for somebody to choose its next step, such as after a plan, or a [milestone](#a-milestone-under-needs-you) waits for its slices | Needs you |
| Human Handoff | The work stopped, and a person has to take over | Needs you |
| Completed | The Workflow ended with its result | Other Work Items, and Needs you until the Pull Request is merged or closed |
| Cancelled | The Workflow was cancelled before its end | Other Work Items |
| Closed | Nothing more happens, for example after the merge | Other Work Items |
| Dormant | It was closed and reopened, and nothing was started since | Other Work Items |
| Not started | It was created without a Workflow | Other Work Items |

Once somebody answered the question of an agent, the pages say "Question answered" until the agent goes on.
After the merge they say "No answer needed", because an answer does not continue the work any more.

## The page of a Work Item

At the top stands what goes on: the [state](#the-states), a sentence such as "Waiting for CI, 4 min", and the latest Stages with how each one went and how long it took.
"Nothing needs you now." says that the work goes on without you.
The link beside the Stages, such as "3 earlier", leads to the ones before them in the timeline.

Below that, from top to bottom:

- **What needs you**: a panel, only while the work waits for you, with everything that you need for the next step.
  Its heading says what to do; see [The panel](#the-panel).
- **Start a Workflow**: starts the first one.
  Once a Workflow was started, it stands at the right.
- **Description**: what the work is about.
  Once a Workflow was started, only its beginning is there until you open it.
  **Edit** in the opened description changes the title and the description.
- **Timeline**: what people and agents said and did, by Attempt and the oldest first.
  Each run of a Stage is one entry with the beginning of what the agent reported; click it to read everything.
  **Jump to latest** leads to what happened last, and opens it when it is the report of a Stage.
  A Stage stands where it started, so a question that it asked and your answer come after it.
  **Amend** corrects something that you told an agent.
- **Write**: a comment or an [instruction](clarification.md#give-an-instruction).

At the right, or at the end on a narrow screen:

- **Details**: repository, Workflow, Change Proposal, the last result of the checks, and when the work started.
- **Issue**: creates a GitHub Issue for the Work Item, or links an open one.
  You see it only where [GitHub collaboration](../operators/github-collaboration.md) is on.
- **Plan revisions**: every plan that a Planner wrote, to read in full on a page of its own, which also says when it was written and whether it was published.
- **Usage**: the estimated cost, and under **Tokens by Stage** what each Stage used.
- **Actions**: what else you can do; see [Actions](#actions).
- **Start a Workflow**: starts another one after the last has ended.
  It is there only while one can start, or to say why the Workflows cannot be read.

When two people do the same thing at the same time, it happens once, and the second one learns who did it.

### The panel

| Heading | When | What it holds |
| --- | --- | --- |
| **Answer the developer**, or another agent | An agent asked | The questions, each with its options and a field, and **Send answers** |
| **Resume the work** | [Human Handoff](human-handoffs.md) | Why the work stopped, what the agent reported, a note for the agent, and **Resume** |
| **Choose how to go on** | The Workflow waits for you to choose its next step | What the last Stage reported, the plan if it wrote one, and each [action](planning.md) that is possible, such as `implement`, with what it does |
| **Merge Pull Request #7** | The Workflow completed | What the last Stage reported, the last result of the checks, what follows after the merge, the link to the Pull Request, and **Ask for changes**, which opens [the Review](#give-a-review) |
| **Close the Work Item** | The Pull Request was merged, and the work did not end | That no agent goes on, and **Close** |

When no action is possible, the panel says so in place of **Choose how to go on**, with the reasons.
It then offers **Give a Review** if a Review would still move the work on, or says why nobody can tell that now.
**Add a note** beside an action opens a field for what the agent should know.
What an action would stop, or wait for first, stands beside its button.

What you began to write stays when the work moves on: it goes to the right side, with the reason why it cannot be sent.

### Actions

While the page reads again what you can do, because the Work Item changed, the buttons of the actions wait, and so does **Submit the Review**.

- An action of the Workflow that takes a text opens its field first; a second click sends it.
  One that is not possible now says why.
- **Resume** starts the Workflow again after it completed; the page names the Stage at which it starts.
- **Close** ends the work, and stops an agent that works on it.
  While it is running, waiting for input, or idle, a confirmation says that closing cancels the active Attempt and stops any agent working on it.
  Choose **Keep open** or press Escape to go back without closing.
  With no active work, closing takes one click.
- **Reopen** undoes the closing, but starts nothing; resuming begins a new Attempt.
  After a merge no agent starts on the Work Item any more, also when it was reopened, so create a new one for more work.
- **Give a Review** opens [the Review](#give-a-review).

A Stage that a Review or an action starts may first wait for another one.
It never starts when the work ends or stops first, such as when the agent that reviews approves, or when the change has a new commit by then, if the page says so.
The timeline then tells that it did not start, and you do it again if the page still offers it, or choose **Resume**.

### Give a Review

**Give a Review** opens a dialog in which you approve the Change Proposal, request changes, or only comment, also on single lines.
What you wrote stays when you close the dialog with **Back** or Escape.

The Review is of the commit that the dialog names.
Omnigrex posts it on the Pull Request as a comment, which GitHub never counts as an approval: where GitHub requires one before the merge, approve on GitHub.

A request for changes starts the Developer in the shipped Workflows `development` and `planned-development`.
Which Reviews start work is up to the [Workflow of the repository](../repository-owners/development-workflow.md#when-a-person-requests-changes); until the merge, agents read it in any case when they next work on the Work Item.
The dialog says beside each verdict which Stage it starts, if any.

After the merge no agent reads a Review, a comment, or an instruction any more, and the page says so.
A closed Work Item offers no Review.

## Usage and cost

The page **Usage** starts with the estimated cost of all work, and then lists that of each repository and each Work Item.
**Show token counts** adds the tokens that they used, until you hide them or leave the page.
A model without a price has tokens and no cost, so the page names it beside the amounts that leave it out.
The cost is an estimate in US dollars at list prices, and not what you pay with a subscription.
It grows while an agent works.
If it stays empty although agents worked, ask your operator to select [an Agent Image that reports usage](../operators/omnigrex-ui.md#usage-and-cost).

## Working from a phone

The same pages work on a phone.
Home, answering, and resuming are made for it: tap the button of an entry under **Needs you**, answer or write a note, and send it.
In a window that is too narrow for a table, each Work Item stands in a list instead, and the token counts stand below its name.

## Pages that update by themselves

Home, the page of a Work Item, and the number in the navigation show a change a few seconds later, whoever made it.
The page **Usage** follows at most every 30 seconds.
What you are writing, an option that you chose, and your place on the page stay.
A plan that you read in full and the form for a new Work Item do not change while they are open.

If a page says that it does not update by itself now, wait: it catches up once Omnigrex answers again.
Do not load it again while you are writing, because that loses the text.
If a page says that Omnigrex did not answer, your sign-in may have ended; copy what you wrote, and load the page again to sign in.

Next: [Questions and instructions](clarification.md).
