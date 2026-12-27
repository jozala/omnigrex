# The conversation of a Work Item

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

Omnigrex stores one conversation per Work Item, forever, and builds the `work_item` input and the context of a resumed Turn from it.
Agents read the title and description with `get_work_item` and the conversation with `list_conversation`, and write to it with `post_message`.
Neither the prompt nor these tools read the Issue on GitHub, so an agent sees an edit or a comment once Omnigrex processed its webhook.

The conversation holds:

- what people and bots wrote in comments on the Issue and on the Work Item's Change Proposal, with the comments that the Issue already had when the Work Item was bound;
- answers, amendments, and steering, and what people did, such as starting the Workflow, asking for a Stage, resuming it, or closing the Issue;
- the messages of agents, their question rounds with the options and the recommendation of each question, and the summary of every outcome;
- a reference to every Stage output and plan revision;
- the comments that Omnigrex posts, Human Handoffs, and refusals;
- every [Review](#reviews) of the Work Item's Change Proposal.

An edited comment shows its current text, and the text of a deleted comment is gone from the prompt and the tools.
That also holds for a comment on an earlier Change Proposal, while a new comment there stays out.
A command in a comment that is older than the Work Item starts nothing.

The entry of a `github_comment` action's comment is its `text` alone: the agent output and the Human Handoff's cause that the comment includes are in the entries of the outcome, the Stage output, and the Human Handoff.
The prompt quotes what people, bots, agents, and Omnigrex wrote, and names an outcome, a Stage output, a plan, and a Human Handoff in one line with the tool that reads it: `list_conversation`, or `get_plan` for a plan.
`list_conversation` returns the newest entries whose texts fit 64,000 characters, says how many older ones it left out, and reads those with its `before` argument.
A Turn after a change of the description is told that it changed, and by whom.
What Omnigrex adds to an Issue is no part of the description that agents read: its hidden markers and the marked block that follows the description, with the `Started from`, `Planned in`, and `Depends on` lines of a created Work Item.

## Reviews

A Review is an entry of the conversation with a verdict, `approved`, `changes_requested`, or `commented` for a review without one, the commit that it judged, a text, and inline comments, each with its file, its lines, and the side of the change it is on.
Omnigrex records every review that is submitted on the Work Item's Change Proposal, whoever submits it, and the Reviewer's own reviews once GitHub accepted them.
A person can also give a Review [in Omnigrex itself](acting-in-omnigrex.md), which needs no repository role, on the head of its Change Proposal; the form names that commit, and when the Change Proposal moved on before the person submitted the Review, Omnigrex refuses it, so that nobody judges a change that they did not see.
The form says of each verdict which Stage it starts, or that it starts nothing and why, or that it stops the work because the Stage used up its budget.
After the merge it says that no agent reads a Review any more, although one may still start a Stage that runs no agent, and a closed Work Item offers no form.
The form takes comments on single lines of the new file.
Omnigrex shows it on the pull request in a comment under the person's name, with the verdict, the commit, the text, and every inline comment with its file and lines; it is never a native review, so it counts for no approval that GitHub requires.
Agents read all of them with `list_reviews`, which returns the newest ones that fit 64,000 characters and reads older ones with its `before` argument, as `list_conversation` does; it reads nothing from GitHub.
A Dispatcher does not have that tool and reads them with `list_conversation`, which returns every Review too.

The record is the evidence of `review_approved` and `review_changes_requested`: the latest Review that the Reviewer submitted in the same activation of its Stage must have that verdict on the Change Proposal's current head.
An approval that somebody gave on GitHub, also one by hand as the Reviewer App, is no such evidence.

A Review keeps its verdict and its commit.
When a review is edited on GitHub, the Review shows the new text and is marked edited; when it is dismissed there, nothing changes, so the Reviewer's approval still counts.
To stop a merge after such an approval, see [New commits and Reviews](../users/workflow-and-labels.md#new-commits-and-reviews).
An inline comment stays as it was when Omnigrex recorded the Review, because GitHub sends Omnigrex no event of its later edit or deletion; `list_review_threads` shows the threads as they are on GitHub, with their replies.

## Mirroring to the Linked Issue

Omnigrex mirrors a Work Item on its Linked Issue, and the Issue on the Work Item ([decision 0106](../decisions/0106-own-work-items-in-omnigrex.md)).
Mirroring runs beside the Workflow: an entry appears in Omnigrex first and on the Issue a moment later, and a failure to mirror it neither stops the work nor fails the agent's `post_message` or `request_clarification`.
The operator can turn it off for the whole installation; [GitHub collaboration](../operators/github-collaboration.md) says what works then, and what is not caught up once it is on again.

Omnigrex posts these entries of the conversation on the Issue, each once and in their order, through the Developer App:

- what people say and do [in Omnigrex itself](acting-in-omnigrex.md), as "**Name** in Omnigrex:" with the text; answers to single questions show the number of each question in the comment with the round, the label of the chosen option, and what the person wrote, and name the questions left open;
- a person's Review in Omnigrex while the Work Item has no pull request; any other one goes on the pull request instead, once and in their order, also when the Work Item has no Linked Issue;
- the messages that agents post with `post_message`;
- question rounds, with the options and the recommendation of each question;
- the notice of every Human Handoff, with its cause, the detail, the output or summary of the `blocked` declaration that caused it, and how to resume; an output that does not fit in the comment beside the rest is left out whole, which the notice says, and stays in Omnigrex.

It does not post the summary of an outcome, a Stage output, or a plan; a Workflow shows those with a [`github_comment` action](workflow-outcomes-and-actions.md).
It does not repeat on the Issue what GitHub already shows: comments and actions of people there, the comments that agents write with `comment_on_pull_request`, and the reviews on the pull request.
A comment shows a person's display name only.
When the deployment sets [`OMNIGREX_UI_URL`](deployment-configuration.md), a comment for a person and an Issue that Omnigrex creates link to the Work Item; the comments for agents and the notices do not.
Omnigrex leaves the deployment's credentials out of everything it mirrors, and it refuses a question round that shows a credential of its own Turn.
A credential that a person wrote on the Issue stays there until somebody removes it there or edits that text in Omnigrex.

The title and the description follow each other in both directions, each on its own.
When one of them was changed on both sides before Omnigrex could mirror it, the last write wins, and the other text stays in the Work Item's history.
An edit of the Issue that Omnigrex hears of late, after a newer text replaced it, stays there too.
The time of a change on GitHub is the time at which the Issue last changed in any way, so something else that touches the Issue meanwhile, such as a label, can let the older of the two texts win.
A title of which Omnigrex could write nothing to the Issue, such as one with control characters only, is refused in Omnigrex.
Omnigrex writes its own additions in a block of the Issue's body after the description, between two hidden markers; keep your text outside that block, since an edit inside it changes nothing in Omnigrex.
Closing or reopening the Issue does the same to the Work Item, and the other way round.
While a closing or reopening in Omnigrex waits for GitHub, it stands, and Omnigrex undoes an opposite act on the Issue.

When GitHub fails, Omnigrex tries up to eight times in all with growing pauses, from one minute up to about an hour, and holds back the later entries of the same Work Item for the same place meanwhile, so their order stays: Reviews on the pull request and entries on the Issue do not wait for each other.
When GitHub refuses an entry for good, such as on a locked or a transferred Issue, or the tries are used up, Omnigrex gives that entry up and goes on with the next one.
The failure stays on the Work Item with its cause and time until mirroring works again: its page in the [Omnigrex UI](deployment-configuration.md#the-ui-listener) shows which part does not work and what to do about it, and the operator finds it in the [log](log-events.md#mirroring-to-github).
An entry that was given up stays off the Issue or the pull request; the conversation in Omnigrex is complete.
