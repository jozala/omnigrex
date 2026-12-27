# Resume and reactivation

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

Adding `omnigrex:run` to the Issue of a Work Item in Human Handoff, or to its current Change Proposal, resumes it, when the actor has at least repository write permission.
On any other Pull Request, `omnigrex:run` does nothing; on the current Change Proposal it acts exactly as on the Issue, as everything below describes, its reports are posted on the Issue, and Omnigrex removes it from the Pull Request.
The resume starts a new Attempt on the latest default-branch Definition snapshot, with fresh budgets and no `workflow.started`.
Its first activation restarts the Stage of the activation the handoff interrupted: the one that declared `blocked` or ended without an outcome, even when another request was queued behind it, or else the one running, or else the first queued.
When a human trigger's budget ran out while another activation was running, the resume restarts that activation, and the refused trigger is not replayed: trigger it again in the new Attempt, whose budgets are fresh.
When an exhausted budget interrupted nothing, the resume restarts the refused Stage, and a refused human trigger gives it its own inputs, such as the text of the refused command or the refused review.
When the handoff interrupted no activation, such as after an effect of the Attempt's ending outcome failed, it restarts the Stage whose effect failed.
It continues the Agent Session of that Stage's Agent Participant.
A resumed `github_checks` Stage runs no Turn: it starts a fresh evaluation of the checks of the Change Proposal's current head, and with no open Change Proposal the resume starts nothing and explains why on the Issue.
A resumed `github_checks` Stage with `on: default_branch` needs no Change Proposal: the resume starts an Attempt whose Stage evaluates the default branch's head when the resumed activation starts, with a fresh deadline, so a commit that landed after the handoff, such as a fix of a failed deployment check, counts.
A resumed `github_merge` Stage runs no Turn either: it starts a fresh merge of the head that the Work Item's latest `review_approved` declaration verified, also when an earlier Attempt declared it, so once the repository owner fixed what refused the merge, such as a missing approvals bypass, `omnigrex:run` merges the approved head; with no open Change Proposal the resume starts nothing and explains why on the Issue.
While the Turn that the handoff, or the Issue's closure, stopped is still finishing, `omnigrex:run`, a reactivating trigger, and a binding label, of another Workflow or on a dormant Work Item, start nothing: Omnigrex explains on the Issue that the trigger can be repeated once the Turn has finished, and removes `omnigrex:run` or the trigger label.
The binding label of the Work Item's own Workflow stays on the Issue, so the explanation says to remove it and add it again.
A new Attempt carries the Work Item's Change Proposal only while its Pull Request is open.
When that Pull Request, or a Pull Request that the Developer App opened from the Work Item's branch with its marker, was merged, no resume, reactivating trigger, or start of a Workflow starts an Attempt, whatever state the latest Attempt ended in: Omnigrex explains on the Issue that the merged work needs a new Issue, and removes `omnigrex:run` or the trigger label.
When it was closed without being merged, the new Attempt works as when the Work Item has no Change Proposal, except that a reactivating review, push, label, or command on that closed Pull Request starts nothing and Omnigrex explains on the Issue that it was closed, and removes the trigger label from the Pull Request.
That explanation is posted once per closed Pull Request and Attempt for each kind of trigger, however many of them arrive, so a Pull Request closed again after a later Attempt is explained again.
A new Attempt also adopts the Change Proposal that the earlier work opened but no outcome verified yet, with the head branch, base branch, and base repository that a CI gate verifies it against.
A Turn of a Work Item without a Change Proposal whose branch `omnigrex/w-<n>` already exists, such as after its Pull Request was closed, works on that branch's head, and its prompt names the Pull Requests from it that were closed without being merged, so the agent can revert what should not be kept before it opens a new Change Proposal from the same branch.
A resumed or reactivated Stage that takes the `change_proposal` input runs without it when the Work Item has no open Change Proposal and the Stage's Role can open one with `open_pr`; when the Role cannot, as a Reviewer cannot, the trigger starts nothing and Omnigrex explains on the Issue that no Change Proposal is open, and so it does for an [action](workflow-triggers.md#declared-actions), whatever the Role.
Adding `omnigrex:run` to the Issue of a Work Item whose latest Attempt completed starts a new Attempt at the Stage of `workflow.started`, from the latest default-branch Definition snapshot, with fresh budgets, in the Agent Participant of that Stage's Agent Profile, and carries the Change Proposal as a resume does.
Anywhere else `omnigrex:run` from such an actor is removed without effect, and from any other actor it is ignored.
After the latest Attempt completed, only a trigger whose `reactivates` names `completed` fires, and after it moved to Human Handoff, only a trigger whose `reactivates` names `human_handoff`.
Such a trigger starts a new Attempt at its own Stage in the same way, a `github_checks` Stage on the trigger's revision, and a `github_merge` Stage on the approved head that the Merge Stage section describes; any other trigger is ignored.
A push to a Work Item in Human Handoff that no trigger reactivates from `human_handoff` only moves the Change Proposal's head, and the resume with `omnigrex:run` works on the new head.
After the Issue's closure cancelled the latest Attempt, a trigger that reactivates from either state fires.
Such a trigger is matched on the Workflow Definition of the current default branch, the one the new Attempt would use, not on the ended Attempt's snapshot.
When the default branch has no valid Definition of the Work Item's Workflow, a trigger that reactivates from the ended Attempt's state in that Attempt's snapshot starts nothing: Omnigrex consumes its label and explains on the Issue why.
A review or push whose revision is no longer the Change Proposal's head starts no Attempt.
A Work Item that was closed and then reopened, such as with its Issue, is dormant, and three triggers start its next Attempt in the same way, each of which ends the dormancy:

- adding the Workflow's binding label `omnigrex:workflow:<name>` again starts the Stage of `workflow.started`, and adding the binding label of another Workflow binds the Work Item to that Workflow and starts its Stage of `workflow.started`; either needs the Workflow's [`started_by`](started-work-items.md) to list `human`, unless a Dispatcher started the Work Item into that Workflow;
- `omnigrex:run` resumes an Attempt in Human Handoff as above, and restarts an Attempt that the closure cancelled, which has no Handoff to resume, at the Stage of `workflow.started`;
- a trigger with `reactivates` starts its own Stage.

While the Work Item is closed, such as with its Issue, `omnigrex:run`, reactivating triggers, and the binding label start nothing: Omnigrex explains on the Issue that it is closed, or that its Change Proposal was merged, after which reopening starts nothing either, and removes `omnigrex:run` or the trigger label, and explains it once for the pushes and once for the reviews, however many of them arrive.
When the Work Item and its Issue differ because GitHub collaboration was off, [One closed, the other open](../operators/github-collaboration.md#one-closed-the-other-open) says which of the two counts.
The binding label of the Work Item's own Workflow stays on the Issue, so its comment says to reopen the Issue, then remove the label and add it again.
The first effect of a new Attempt cancels the Work Item's scheduled Participant retention, so the retention is cancelled only once the Attempt is recorded.
The next retires the question rounds of the earlier Attempts, so an answer to an earlier question, or an `/omnigrex amend` of such an answer, reaches no Turn of the new Attempt.
The binding label of another Workflow starts that Workflow also without a closure, whenever no Attempt is active: after the last Attempt completed, or in Human Handoff.
While an Attempt is active, idle and waiting ones included, that label is rejected: Omnigrex removes it and names the active Attempt in a comment.
The binding label of the Work Item's own Workflow does nothing on a Work Item that is neither closed nor dormant; `omnigrex:run` starts that Workflow again.
The binding label of the Workflow that a Dispatcher started a Started Work Item into restarts it without a `started_by` check, also after another Workflow ran on it, while any other Workflow's `started_by` must list `human`, and the Started Work Item keeps its link to its Source Work Item either way.
A start of another Workflow removes the earlier Workflow's binding label from the Issue, and the new Workflow's Definition projects the states from then on, so none of the earlier Workflow's labels stays.
Its Stages run in Agent Participants of the new Workflow, one per Agent Profile, with fresh Agent Sessions; the earlier Workflow's Participants are no longer used.
When retention already collected a Participant's state, the new Attempt runs that Agent Profile as a new Agent Participant with a fresh Agent Session.
The first agent Turn after a resume from Human Handoff receives the Human Handoff's cause and detail, and what humans wrote in the [conversation](work-item-conversation.md) since the Work Item moved to Human Handoff: the newest whole texts that fit in 16000 characters, oldest first, each quoted and attributed to its author, without what agents, Apps and bots, and Omnigrex itself wrote.
The comment of a command counts as written, and so does an action in Omnigrex that a person gave a text, while one without a text does not.
The action, the command, or the Review, in Omnigrex or on the Code Host, whose Stage had used up its budget, and which therefore moved the Work Item to Human Handoff, counts too.
What counts is the order in which Omnigrex recorded the conversation and not the times of its entries, so a comment that reached Omnigrex after the Human Handoff counts.
When the resumed Stage runs no agent, such as a `github_checks` Stage, that is the first Turn of the next agent Stage, whatever starts it.
When the Work Item moves to Human Handoff again before any agent Turn, the first one after that receives what humans wrote since the first of these Human Handoffs, with the cause and detail of the one that was resumed last.
Otherwise a reactivating trigger's Stage, and a restart after a completed Attempt, receive none of them.
On a new Agent Participant, that Turn's prompt also names the Change Proposal that the interrupted work left, since its Session holds no memory of it.
