# Turn GitHub collaboration off or on

[Operator guide](README.md) · [Deployment configuration](../reference/deployment-configuration.md#policy-networking-and-storage)

Omnigrex works with GitHub in two ways.
It always needs the repository with its pull requests, checks, and merges.
With GitHub collaboration it also mirrors Work Items on [Linked Issues](../reference/repository-configuration.md#mirroring-to-the-linked-issue), shows states as labels, and takes labels and `/omnigrex` commands; `OMNIGREX_GITHUB_COLLABORATION` turns that off for the whole installation.
It is `on` by default.

Leave it `on` when people want to use Issues, also beside the [Omnigrex UI](omnigrex-ui.md).
Turn it `off` when everybody works in the UI and Omnigrex should not touch Issues at all.
Turn the UI on before you turn this off: without both, only a push or a Review still moves work on.

In the [UI](../reference/repository-configuration.md#acting-in-omnigrex-itself) people create Work Items, start Workflows, answer questions, comment, give instructions, run declared actions, resume, close, reopen, and give Reviews with either value; with `off` the UI offers nothing about Issues.

## Turn it off

Set `OMNIGREX_GITHUB_COLLABORATION=off` and recreate the orchestrator; a mere restart keeps the old value:

```sh
docker compose up -d --force-recreate orchestrator
```

Every Work Item then goes on as one without a Linked Issue:

- Omnigrex reads and writes no Issue, Issue comment, or label, and nothing that people do there changes a Work Item.
- Nobody can create an Issue for a Work Item in Omnigrex or link one; the refusal says why.
- Labels and `/omnigrex` commands on a pull request do nothing, which the [log](../observability/application.md) tells.
- Pushes, reviews, checks, and merges count as before, a plain comment on a pull request reaches the agents, and a person's Review in Omnigrex is still posted on the pull request.
- The labels, comments, and indicators in Workflow Definitions have no effect; the Definitions stay valid, and `doctor` passes and names each Definition with those kinds.

The links to the Issues stay stored.
A pull request that already says `Closes #<number>` still makes GitHub close that Issue when it is merged, and so does one of a Turn that was requested before you turned it off.
That holds also for a Workflow with `close_on_merge: false` that starts meanwhile, because Omnigrex takes no such line out while it is off; when you turned it on again before the merge, the Work Item is closed with the Issue.

Keep the permissions and event subscriptions of the [GitHub Apps](github-apps.md) as they are: `doctor` requires them with either value.

## Turn it on again

Set it to `on` and recreate the orchestrator with the same command.
Work Items and their Linked Issues follow each other from then on, and nothing of the time before is caught up:

- What people and agents said or did in Omnigrex meanwhile never appears on the Issue, questions and Human Handoff notices included, and neither does what still waited to be mirrored when you turned it off.
- Comments, edits, and labels that people made on the Issue meanwhile stay unknown to Omnigrex; to start a Workflow, remove its binding label and add it again.
- The labels that show states on the Issue stay as they were until the states of the Work Item change next.
- A Work Item that a Workflow created meanwhile has no Issue until somebody asks for one.
- When only one of a Work Item and its Issue was closed or reopened, the two stay different.

### Titles and descriptions that differ

The next edit of the title or the description in Omnigrex writes both to the Issue.
An edit on the Issue brings over only the text that was edited, and makes Omnigrex write too when the Work Item has a text that the Issue lacks.
When Omnigrex writes, the Work Item first takes over a text that was changed only on the Issue, by an unknown author.
When both sides changed the same text, the later one wins, so the text of the Work Item can lose; the other one stays in the Work Item's history.
[Mirroring to the Linked Issue](../reference/repository-configuration.md#mirroring-to-the-linked-issue) says which time counts for the Issue.

### One closed, the other open

An edit of a text does not change that.
What people do from then on does:

- Closing or reopening the Issue closes or reopens the Work Item, by the state that the Issue has then.
- A label or command that starts an Attempt, such as a binding label on the Issue, or `omnigrex:run` on the Issue or the pull request, reopens a closed Work Item whose Issue is open, and starts no Attempt while the Issue is closed.
  A review or a push goes by the Work Item alone.
- Closing or reopening the Work Item in Omnigrex, or its closing after a merge, does the same to the Issue.

An Attempt that is still active goes on whatever the Issue shows, so a label or command that starts another of its Stages, an answer, or a comment counts on a closed Issue too.
