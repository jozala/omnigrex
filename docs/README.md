# Omnigrex documentation

Choose a guide by the responsibility you have right now.
The same person may use several guides.
These audiences are distinct from the Developer, Reviewer, Planner, and Dispatcher agent [Roles](../CONTEXT.md#agents).

| Audience | You are here to… | First outcome |
| --- | --- | --- |
| [User](users/README.md) | Assign work and review results in GitHub | [Complete your first Work Item](users/first-work-item.md) |
| [Repository owner](repository-owners/README.md) | Connect a project and configure its agents | [Prepare a repository](repository-owners/connect-a-repository.md) |
| [Operator](operators/README.md) | Deploy and maintain an installation | [Install Omnigrex](operators/installation.md) |
| [Contributor](contributors/README.md) | Develop Omnigrex itself | [Set up development](contributors/development.md) |

## How the responsibilities fit together

An operator provides an installation, GitHub App identities, provider credentials, execution capacity, and operational maintenance.
A repository owner grants repository access, publishes Agent Profiles and any required skills or environment configuration, and coordinates preflight with the operator.
A user creates Work Items and supervises their Change Proposals in GitHub.
A contributor changes the Omnigrex application and qualifies its behavior.

For a new self-hosted setup, follow **operator installation -> repository onboarding -> first Work Item**.
No shell access to the installation is required for everyday GitHub use.

## Current status

Omnigrex runs the Workflows that a repository defines; the legacy code-defined Workflow and its coordinator have been removed.
Omnigrex owns each [Work Item](../CONTEXT.md#work), with its title, description, and [conversation](reference/repository-configuration.md#the-conversation-of-a-work-item), and agents read these and not the Issue on GitHub.
A Work Item may have one Linked Issue, which [mirrors it](reference/repository-configuration.md#mirroring-to-the-linked-issue); one without it runs all the same, and labels and Issue comments are skipped.
People act through GitHub in this revision, so every Work Item that a person starts begins as an Issue; a later release brings [a UI of Omnigrex's own](reference/repository-configuration.md#acting-in-omnigrex-itself).
A Workflow Definition `.omnigrex/workflows/<name>.yaml` on the default branch, validated against the schema that [`omnigrex workflow-schema`](reference/commands.md#workflow-schema) writes, starts on a Work Item when a maintainer adds the label `omnigrex:workflow:<name>` to its Issue, or when a Dispatcher Stage starts it as a [Started Work Item](reference/repository-configuration.md#started-work-items), as far as the Definition's `started_by`, when present, admits each.
The coordinator then starts an Attempt on the Definition snapshot, runs the Stage that `workflow.started` activates as one Turn of its Agent Profile, and records the outcome the Turn declares through `complete_stage`.
An outcome's `omnigrex_event` action activates the Stage that subscribes to the event, such as a Reviewer Stage that declares `review_approved` or `review_changes_requested` after its recorded [Review](reference/repository-configuration.md#reviews) of the Change Proposal's current head, and a fix Stage of the Developer Profile that continues the Developer's Agent Session.
A Started Work Item reports to its Source Work Item through [events sent with `to: source`](reference/repository-configuration.md#events-to-the-source-work-item), and Omnigrex sends `work_item.closed` when it is closed, so a Dispatcher Stage that subscribes with `from: started` wakes when a Started Work Item finishes, asks, stops, or closes.
Outcome and `on_start` actions add or remove Issue labels, post Issue comments, replace the Work Item's description, or create a Work Item, in order, and the Definition's [state indicators](reference/repository-configuration.md#state-indicators) show the active Stage and the Attempt's state as Issue labels.
Each Stage activates at most `max_activations_per_attempt` times per Attempt, once by default.
A [`github_checks` Stage](reference/repository-configuration.md#ci-gate-github_checks-stages) gates the Workflow on the checks of the Change Proposal head: the coordinator polls the selected checks itself, runs no Turn while it waits, and decides the outcome `passed`, `failed`, or `timed_out`.
With [`on: default_branch`](reference/repository-configuration.md#checks-on-the-default-branch), it waits instead for the checks of the default branch's head as it was when the Stage started, such as the deployment checks that run only after a merge, and needs no Change Proposal.
A [`github_merge` Stage](reference/repository-configuration.md#merge-stage-github_merge-stages) merges the head that the Reviewer approved with the Developer App, also without a Turn, and decides `merged`, or `conflicted` for a Change Proposal that conflicts with its base branch or is behind one that requires up-to-date branches.
A [`repository_publish` Stage](reference/repository-configuration.md#publish-stage-repository_publish-stages) writes a plan that Omnigrex holds into the repository through a Side Pull Request, which is never the Change Proposal, and, with `merge`, merges it once the default branch's required checks pass, also without a Turn.
An exhausted budget, an effect that fails for good, a Turn that ends without a declared outcome, a CI deadline without a `timed_out` outcome, a Change Proposal that changed under the CI gate or the merge Stage, checks that can never be read, a merge Stage that cannot merge, such as for no approval, a refused merge, or a refused read, or whose deadline passes, or a publish Stage that cannot publish or merge its plan, such as for no plan to publish, a refused write or merge, or a Side Pull Request that someone else changed, moves the Work Item to Human Handoff: no Stage runs any more, the Issue gets the Definition's `human_handoff` indicator, if it declares one, the Workflow's `on_handoff` actions run once, and Omnigrex posts a notice with the cause on the Issue.
A label that does not bind is removed with one explanatory comment.
A Developer, Reviewer, Planner, or Dispatcher Stage that defines a `needs_human_input` outcome can ask the humans a question and wait for the answer in the same Stage; see [clarification and steering](users/clarification.md).
A Stage can also subscribe to human triggers: an Issue label a person adds, an action that the Stage declares and a person runs with an `/omnigrex <name>` comment, a Review of the Change Proposal, or a push to it, each fired on GitHub only by an actor whose repository role meets the trigger's policy; see [Workflow triggers](reference/repository-configuration.md#workflow-triggers).
One activation runs at a time per Work Item, and later requests queue behind it in order.
After an outcome that neither emits an event nor ends the Attempt, the Attempt is idle until a human trigger starts its next Stage, and the Definition's [`idle` indicator](reference/repository-configuration.md#state-indicators) shows it.
An agent may declare its outcome with a long [Stage output](reference/repository-configuration.md#outcome-guidance-and-published-output), such as a plan or a report, which actions publish whole as Markdown in a comment, the description, or a new Work Item.
A Planner Stage declares `plan_published` with the plan as its output: the [planned-development Workflow](repository-owners/planning-workflow.md) puts the plan in the Work Item's description and waits for `/omnigrex implement` or `/omnigrex replan`, and [new-Issue planning](repository-owners/new-issue-planning.md) publishes it as a new Work Item on which a human starts the development Workflow; see [planning](users/planning.md).
Adding `omnigrex:run` to an Issue in Human Handoff resumes it in a new Attempt on the current Definition snapshot, and a trigger marked `reactivates` starts a new Attempt after the latest one completed or moved to Human Handoff, as the states it names allow.
Once no Attempt is active, a person can start another Workflow on the same Work Item.
Omnigrex closes the Work Item and its Issue [after its Change Proposal was merged](users/workflow-and-labels.md#after-a-merge), unless the Definition sets `close_on_merge: false`.
Closing the Issue ends the Work Item too, and reopening it leaves the Work Item dormant until its binding label, `omnigrex:run`, or any trigger whose `reactivates` names a state starts its next Attempt.
The execution platform, the generic MCP gateway with its GitHub capabilities and `complete_stage`, Agent Profiles, Role Policies, execution backends, and doctor remain.
The database starts from one clean schema baseline, and startup refuses a database that holds the migration history of any earlier baseline.
There is no migration path from an earlier baseline; follow [Installations that need a fresh database](operators/upgrades.md#installations-that-need-a-fresh-database).
The [milestone and slice templates](repository-owners/deliver-a-milestone.md) combine these primitives to deliver a milestone in slices: a Planner designs it with a human, whose `/omnigrex dispatch` approves the design, a Dispatcher starts and follows the slices, each of which merges on its own, and the Planner accepts the delivery against the approved design.
The user guides follow the [development Workflow](repository-owners/development-workflow.md), and the [planning guide](users/planning.md) the two planning templates; [Commands and labels](users/commands.md) lists every `/omnigrex` command and Omnigrex label; the remaining guides marked as describing the legacy Workflow record removed behavior.

## Look up a contract

- [Repository configuration](reference/repository-configuration.md): file locations, fields, authority, and lifecycle.
- [Deployment configuration](reference/deployment-configuration.md): settings, defaults, and configuration layers.
- [Commands](reference/commands.md): operational commands, arguments, and exit behavior.
- [Domain language](../CONTEXT.md): the terminology used throughout the project.

## Understand the design and its history

Current task guides describe supported behavior.
Plans, accepted decisions, and test evidence explain intent or a particular revision; they do not independently prove that a release is deployed or qualified.

- [Architecture overview](contributors/architecture.md).
- [Decision log](decisions/README.md), including the index of existing ADRs.
- [Plans and specifications](plans/README.md).
- [Experiments](experiments/README.md).
- [Live dogfooding evidence](dogfooding.md).
- [Project vision](../project-concept.md), including future capabilities.

## Maintain the documentation

Give each procedure one authoritative home and link to it from other audiences.
Use focused task pages with prerequisites, steps, and a recognizable success condition.
Keep current instructions separate from historical evidence and identify planned behavior explicitly.
See [contributor documentation guidance](../CONTRIBUTING.md#documentation) for verification and writing conventions.

[Back to the project](../README.md)
