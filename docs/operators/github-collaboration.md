# Turn the collaboration on GitHub off or on

[Operator guide](README.md) · [Deployment configuration](../reference/deployment-configuration.md#policy-networking-and-storage)

Omnigrex works with GitHub in two ways.
It always needs the repository with its pull requests, checks, and merges.
It also mirrors Work Items on [Linked Issues](../reference/repository-configuration.md#mirroring-to-the-linked-issue), shows states as labels, and takes labels and `/omnigrex` commands; `OMNIGREX_GITHUB_COLLABORATION` turns this second part off for the whole installation.
It is `on` by default.

Leave it `on` until the release that brings the Omnigrex UI: until then people start and answer work only through GitHub, so with it off nobody can.

## Turn it off

Set `OMNIGREX_GITHUB_COLLABORATION=off` and restart the orchestrator.
Every Work Item then goes on as one without a Linked Issue:

- Omnigrex reads and writes no Issue, Issue comment, or label, and nothing that people do there changes a Work Item.
- Nobody can create an Issue for a Work Item in Omnigrex or link one; the refusal says why.
- Labels and `/omnigrex` commands on a pull request do nothing, which the [log](../observability/application.md) tells.
- Pushes, reviews, checks, and merges count as before, a plain comment on a pull request reaches the agents, and a person's Review in Omnigrex is still posted on the pull request.
- The labels, comments, and indicators in Workflow Definitions have no effect; the Definitions stay valid, and `doctor` passes and names each Definition with those kinds.

The links to the Issues stay stored.
A pull request that already says `Closes #<number>` still makes GitHub close that Issue when it is merged, and so does one of a Turn that was requested before the restart.

Keep the permissions and event subscriptions of the [GitHub Apps](github-apps.md) as they are: `doctor` requires them with either value.

## Turn it on again

Set it to `on` and restart the orchestrator.
Linked Issues sync from then on, and nothing of the time before is caught up:

- What people and agents said or did in Omnigrex while it was off, and what still waited to be mirrored when it was turned off, never appears on the Issue.
- Comments, edits, and labels made on GitHub meanwhile stay unknown to Omnigrex; add a binding label again to start its Workflow.
- A Work Item and its Issue of which only one was closed or reopened stay different for now.
- A Work Item that a Workflow created meanwhile has no Issue until somebody asks for one.

The next edit of a title or description on either side, or closing or reopening the Work Item in Omnigrex, brings the two together again: the Issue then gets the title, the description, and the state that the Work Item has.
A title or description that somebody changed only on the Issue meanwhile is taken over by the Work Item at that write, by an unknown author.
