# Workflow triggers

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

Each Stage lists its `triggers`.
A trigger has exactly one kind member and, for a human trigger, the optional modifiers `actor` and `reactivates`; a `github_label` trigger also takes `on`, and an `omnigrex_action` trigger takes `description`, `input`, and `reactivates` only.

| Kind | Value | Fires when |
| --- | --- | --- |
| `omnigrex_event` | An event name | An outcome or `on_start` action emits the event, or the Attempt starts for `workflow.started`; with `from: started`, a Started Work Item sends the event to this Work Item |
| `github_label` | A label name | An actor adds the label to the Work Item's Issue, or with `on: change_proposal` to its current Change Proposal |
| `omnigrex_action` | An action name | A person runs the [declared action](#declared-actions) `<name>`, on GitHub with a new comment on the Work Item's Issue or on its current Change Proposal whose first nonblank line is exactly the words `/omnigrex <name>`, with any number of spaces between them |
| `review` | `approved` or `changes_requested` | A person gives a [Review](work-item-conversation.md#reviews) with that verdict of the Work Item's Change Proposal |
| `github_push` | `change_proposal` | An actor pushes to the head branch of the Work Item's Change Proposal; the Developer App must subscribe to the [Push event](../operators/github-apps.md) |

```yaml
triggers:
  - omnigrex_event: fix.requested
  - github_label: work:redo
    actor: maintain
  - omnigrex_action: polish
    description: Polish the wording of the greeting.
  - github_label: work:fix
    on: change_proposal
  - review: changes_requested
  - github_push: change_proposal
    reactivates: [completed]
```

`actor` is the lowest repository role that may fire the trigger: `write`, the default, `maintain`, or `admin`.
Omnigrex reads the actor's repository `role_name`, and a custom repository role counts only as the legacy permission GitHub reports for it, `read`, `write`, or `admin`.
Omnigrex checks a role only for what people do on GitHub: a person who gives a [Review](work-item-conversation.md#reviews) or runs an [action](#declared-actions) [in Omnigrex itself](acting-in-omnigrex.md) needs none.
An event that an actor below the policy causes on GitHub is ignored, and so is every event that a GitHub App, a bot, or Omnigrex itself causes, whatever the policy.
`reactivates` names the finished Attempt states from which the trigger starts a new Attempt at its Stage, as [Resume and reactivation](resume-and-reactivation.md) describes: a non-empty list of unique states, `completed` and `human_handoff`, or `true` for both.
`false`, the default, reactivates from neither.
`omnigrex_event` triggers take no modifier but `from: started`, which [Events to the Source Work Item](started-work-items.md#events-to-the-source-work-item) describes.
`on` is where the label is added: `issue`, the default, or `change_proposal`, the Work Item's current Change Proposal.

A `github_label` trigger is edge-triggered: the addition fires it, never the label's presence.
Omnigrex removes the label when its activation starts or its queued request is dropped or ends with the Attempt, through a Human Handoff or an outcome that ends the Attempt, so the label stays on the Issue or the Pull Request it was added to while the request waits in the queue, also when GitHub delivers the event again; a request that the budget refuses consumes it at once.
Its label is never a label that Omnigrex owns or an indicator of its Definition.
One occurrence activates at most one Stage, so no two triggers of a Definition name the same action, or the same label, review verdict, or push target on the same target; one Stage may subscribe a label on the Issue and another the same label on the Change Proposal.

A trigger with `on: change_proposal` fires only on the Work Item's current Change Proposal, in the Work Item's repository, and resolves it as reviews and pushes do, below; on any other Pull Request, and while the Work Item has none, the label starts nothing.
Its actor policy applies as on the Issue, and so does every report of a trigger that starts nothing, such as for a closed Issue or merged work: it is posted on the Issue, and the trigger label is removed from the Pull Request.
Unlike a label on the Issue, it provides the `change_proposal` input.

A review or push trigger fires only for the Work Item's Change Proposal: a review of that Pull Request, or a push to its head branch, in the Work Item's repository.
Before an outcome recorded the Change Proposal, it is the one open Pull Request of the Work Item's branch that the Developer App opened with the Work Item's marker; without one, reviews and pushes start nothing.
A review or push trigger carries the Change Proposal revision it saw, the review's commit or the pushed head, so its Stage may take the `change_proposal` input.
A label trigger or an action carries no revision, and no human trigger provides `event`.
Every Turn still works on the Work Item's Change Proposal: an activation's first Turn at the revision of its request, if any, and every other Turn at the head when the Turn was first submitted, so a continuation works on what an earlier Turn of the activation pushed.
A Change Proposal that was closed or merged is worked on by no Turn: the Turn's submission moves the Work Item to Human Handoff with the cause `CHANGE_PROPOSAL_CHANGED`, as a CI gate does, and so does the submission of a Stage that takes `change_proposal` when the Work Item has none, except on a resume.
A Turn of a Work Item whose Change Proposal no outcome recorded yet works on the one open Pull Request that the Developer App opened from the Work Item's branch with its marker, if there is one, at its head when the Turn was first submitted, and its prompt names that Pull Request.
When such a Turn declares the Pull Request published, the Pull Request becomes the Work Item's Change Proposal with the head branch, base branch, and base repository that Omnigrex read when the Turn first adopted it, so a CI gate verifies it as it verifies one that `open_pr` opened, and a Pull Request retargeted after that read hands the gate off with the cause `CHANGE_PROPOSAL_CHANGED`.

## Declared actions

An `omnigrex_action` trigger declares a Human Action, with which a person starts its Stage:

```yaml
triggers:
  - omnigrex_action: translate
    description: Translate the greeting into the language that you name.
    input: required
    reactivates: [completed]
```

Its name is a lowercase word of letters, digits, and inner hyphens of at most 32 characters, and never `answer`, `amend`, or `steer`, which the [collaboration commands](commands.md#work-item-collaboration-commands) keep.
`description` is required and tells the person who chooses the action what it does, in at most 300 characters, which Omnigrex shows on one line.
`input` says whether the action takes a text: `optional`, the default, `required`, or `none`.
The text reaches the Stage as its `comment` input, cut to 4000 characters, and stands whole in the action's entry of the [conversation](work-item-conversation.md).
A Stage whose `inputs` have neither `comment` nor `work_item` does not get the text, so declare its action with `input: none`.
A text given to an action with `input: none` does not stop the action and is no input of its Stage, but its entry in the conversation keeps it.
A Stage that requires the `comment` input cannot declare an action with `input: none`.

Every way to run an action runs it, so it takes no `on`, and one action starts the same Stage wherever a person runs it.
On GitHub that is the command `/omnigrex <name>`, on the Work Item's Issue or on its current Change Proposal, with the text on the lines after it.
The command needs repository write permission; an action takes no `actor`, so use a `github_label` trigger with `actor` where only a maintainer may start the Stage.
A label carries no text, so that Stage cannot require the `comment` input.
A command on the Issue whose name no Stage declares gets the feedback of an invalid [collaboration command](commands.md#work-item-collaboration-commands), which also lists the declared actions of the Work Item's Workflow with their Stages and descriptions.
On a Pull Request, a command that no Stage declares, and every collaboration command, is ignored without feedback.

An action whose Stage requires the `change_proposal` input, or is a `github_checks` Stage on the Change Proposal, works on the Work Item's current Change Proposal while it is open.
Without an open one, or without its required text, the action starts nothing, and Omnigrex explains on the Issue why the command did not run.
Once the latest Attempt ended, an action whose `reactivates` does not name that state starts nothing either, and its command is ignored without a comment.

## The activation queue

One activation runs at a time per Work Item.
A trigger that fires while another activation is active or waiting for human input queues its request behind it, in arrival order, and a queued request uses its Stage's budget like any activation.
A newer request for a Stage replaces that Stage's queued one, which ends dropped as `SUPERSEDED` without using the budget, and the newer request takes the last position.
A queued request whose revision is no longer the live Change Proposal head when it reaches the front ends dropped as `STALE_REVISION`, without running, whoever moved the head.
A queued request also ends without running when the Attempt ends or goes to Human Handoff before its turn, such as when the Reviewer agent approves while a person's Review waits: the person then does it again, or resumes the work.
The timeline of the Work Item says of both that the Stage did not start; it says nothing of a request that a newer one replaced, nor of what waited when the Work Item was closed, since the closing ends all work.
After a CI gate, the live head is the one its last poll read from the Pull Request, also when other evidence was unavailable; a poll that could not read the Pull Request checks no queued request.
After a [Stage on the default branch](ci-gate.md#checks-on-the-default-branch), whose polls read no Pull Request, the live head is the one Omnigrex reads from the Pull Request once the Stage decided an outcome that neither ends the Attempt nor hands off.
When that read fails, the Work Item has no Change Proposal, or its Change Proposal was replaced, there is no live head, and the outcome checks no queued request.
A human trigger over its Stage's budget moves the Work Item to Human Handoff with the cause `LIMIT_EXHAUSTED`, naming the refused Stage and the activation that was running, if any, unless the Stage's `on_limit_exhausted` routes the exhaustion, and a redelivery of the same event changes nothing more.
A Human Handoff stops the Turn that is running once the execution platform accepted its request, ahead of any effect still waiting to be retried, and after a submission still in flight, which the platform may yet accept, and Omnigrex refuses that Turn's GitHub mutations and clarification requests, such as publications, comments, reviews, and questions, from then on.
A Turn whose submission failed for good leaves nothing to stop.
A trigger that arrives while the Attempt is completing starts nothing.

## Routing an exhausted budget

A Stage's `on_limit_exhausted` may emit one `omnigrex_event` that a Stage of the same Workflow subscribes to, the handling Stage:

```yaml
    on_limit_exhausted:
      - github_label_add: work:development-limit
      - omnigrex_event: development.exhausted
```

When an event or a human trigger is refused by the Stage's used budget, the hook's actions run in order, but no Human Handoff happens: the event requests the handling Stage like any `omnigrex_event`, and the Workflow's `on_handoff` does not run.
The handling Stage may be of any kind, but keeps its kind's trigger rules: the event carries no Change Proposal head, so it cannot provide the `change_proposal` input or activate a `github_checks` Stage on the Change Proposal, while a `github_checks` Stage with `on: default_branch`, which needs no head, may handle the exhaustion of an agent Stage.
Its `event` input names the Stage whose budget was used up and why the budget refused the activation.
A Stage's `on_limit_exhausted` routes at most once per Attempt: the Stage's next exhaustion in the same Attempt runs the hook's other actions and moves the Work Item to Human Handoff, as an `on_limit_exhausted` without an event does.
The handling Stage's own budget applies, and its exhaustion moves the Work Item to Human Handoff, so its own `on_limit_exhausted` emits no event.
A Definition whose `on_limit_exhausted` emits more than one event, an event that no Stage subscribes to, or an event whose handling Stage routes its own exhaustion is rejected.
