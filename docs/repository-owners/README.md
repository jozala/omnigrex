# Configure a repository for Omnigrex

You own the project's Agent Profiles, skills, development environment, and repository access.
An [operator](../operators/README.md) provides the running installation, GitHub App identities, credentials, and execution capacity.
You may perform both responsibilities yourself.

## First setup

1. [Connect a repository](connect-a-repository.md).
2. [Configure its agents](configure-agents.md).
3. [Adopt the development Workflow](development-workflow.md), in which agents implement, check, and review a Work Item, and optionally a planning template, as [planning and implementation consent](#planning-and-implementation-consent) describes, or the milestone templates, as [deliver a milestone](deliver-a-milestone.md) describes.
4. Coordinate operator preflight, then follow [Your first Work Item](../users/first-work-item.md).

## Customize the project

- [Repository skills](repository-skills.md): engineering procedures loaded from the working checkout.
- [Development environments](development-environments.md): prebuilt images, required capabilities, and tool installation.
- [Tool paths and caches](tool-paths-and-caches.md): disk-backed scratch and reusable caches.
- [CI gate](../reference/repository-configuration.md#ci-gate-github_checks-stages): a `github_checks` Stage that waits for the Change Proposal's checks before review.
- [Started Work Items](../reference/repository-configuration.md#started-work-items): a `DISPATCHER` Stage that creates Work Items and starts a Workflow on each, admitted by the started Workflow's `started_by`.
- [Events to the Source Work Item](../reference/repository-configuration.md#events-to-the-source-work-item): `to: source` events and `work_item.closed`, which wake a Dispatcher Stage that subscribes with `from: started`.
- [Merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages): a `github_merge` Stage that merges the approved Change Proposal, and the approvals bypass it needs on a branch that requires approving reviews, which [Deliver a milestone](deliver-a-milestone.md#merge-into-a-branch-that-requires-approving-reviews) sets up step by step.
- [Publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages): a `repository_publish` Stage that writes an Omnigrex-held plan into the repository through a Side Pull Request.
- [Repository configuration reference](../reference/repository-configuration.md): supported files, schemas, and provenance.
- [Troubleshooting](troubleshooting.md): configuration and onboarding failures.

Several Profiles may share a Role, and each agent Stage names the one it runs.
Creating another Profile does not add a new Role.

## What people see of your Workflow

People work with your Workflow in the [Omnigrex UI](../users/omnigrex-ui.md), on a GitHub Issue, or both.
A Work Item needs no Issue, so write a Definition that works without one:

- **Actions are buttons.**
  Each [`omnigrex_action`](../reference/repository-configuration.md#declared-actions) of the Workflow is a button on the page of the Work Item, with its name on the button and its `description` above it.
  Write the description for the person who decides, in one sentence that says what happens then.
  With `input: required` the button needs a text, and with `input: none` it takes none.
- **Labels and comments need an Issue.**
  Without one, Omnigrex skips every state indicator, every `github_label` trigger, and every `github_label_add`, `github_label_remove`, and `github_comment` action, and the Workflow runs on.
  The UI shows the state, the Stage, and what the agents say anyway, so you lose nothing by leaving them out.
- **What people must know belongs in the Work Item**, such as in the description that a plan writes, and not only in a `github_comment`.
- **The order of the Stages is yours**, and the UI shows a Stage under its name, so choose names that people understand.

A person's Review can start a Stage, too, when your Workflow says so: in the shipped `development` and `planned-development`, [a request for changes starts the Developer](development-workflow.md#when-a-person-requests-changes).

## When GitHub collaboration is off

The operator can [turn GitHub collaboration off](../operators/github-collaboration.md) for the whole installation.
Your Workflow Definitions stay valid, and every Work Item then runs like one without an Issue.
So give each Stage that a person starts an [`omnigrex_action`](../reference/repository-configuration.md#declared-actions) trigger beside its `github_label`, so that people can run the action [in Omnigrex itself](../reference/repository-configuration.md#acting-in-omnigrex-itself).
Leave out a Stage whose label only a maintainer may use, by its `actor`: an action takes no `actor`, so with one everybody who may act could start the Stage, as [Declared actions](../reference/repository-configuration.md#declared-actions) says.
The `actor` of a `review` trigger is no such gate either: it counts for reviews on GitHub, and a [Review given in Omnigrex](../reference/repository-configuration.md#reviews) needs no role, so everybody whom the authentication proxy lets in can approve there.
A `github_push` trigger, a `review` trigger, and the CI, merge, and publish Stages work without it.

## Planning and implementation consent

[Adopt the planned-development Workflow](planning-workflow.md) to let a Planner write a plan into the Work Item's description before a human authorizes the implementation with the action `implement`.
[Adopt new-Issue planning](new-issue-planning.md) to let a Planner publish its plan as a new Work Item instead, on which a human then starts the development Workflow, so implementation waits for a human's consent there too.
A `PLANNER` Profile can also serve a planning Stage of your own Workflow Definition, as the [repository configuration reference](../reference/repository-configuration.md#other-definition-rules) describes.

## Milestone delivery

[Deliver a milestone](deliver-a-milestone.md) with the `milestone` and `slice` templates: a Planner designs the milestone with a human, who approves the design with the action `dispatch`, a Dispatcher starts and follows the slices, each slice plans, writes acceptance tests, implements, passes CI and two reviews, and merges, and the Planner accepts the delivery against the approved design.
The guide also explains how to change the templates and recommends the branch rules that let Omnigrex merge into a default branch that requires approving reviews.

[Documentation hub](../README.md)
