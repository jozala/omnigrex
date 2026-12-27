# Outcomes, actions, and published output

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

Every outcome of an agent Stage has one of these kinds, which says who may declare it with which evidence:

| Kind | Roles that declare it | Evidence and effect |
| --- | --- | --- |
| `change_proposal_published` | Developer | The open Change Proposal stands at a head that Omnigrex published for the Work Item, in this Turn or, if no such outcome reported it yet, in an earlier one, or this Turn opened it |
| `review_approved`, `review_changes_requested` | Reviewer | The Reviewer's own [Review](work-item-conversation.md#reviews) with that verdict of the current head |
| `plan_published` | Planner | The plan as the Stage output, which becomes the next [plan revision](workflow-definitions.md#other-definition-rules) |
| `done` | Developer, Reviewer, Dispatcher | None |
| `needs_human_input` | Every Role | A question that waits for its answer, or human input that arrived during the Turn; the Stage waits too, and goes on with the answer or the input |
| `blocked` | Every Role | None; the Work Item moves to Human Handoff with the summary as the reason |

An agent Stage's outcome may carry a `description` of 1 to 1000 characters that says when to declare it.
The Turn's prompt lists every outcome of its Stage as `- <name> (<kind>)`, followed by `: <description>` on the same line when the outcome has one.
A `github_checks`, `github_merge`, or `repository_publish` outcome takes no description, since no agent declares it.

```yaml
outcomes:
  published:
    kind: change_proposal_published
    description: Declare once the Change Proposal you published implements the whole Work Item.
    actions:
      - github_comment:
          text: The Change Proposal is ready.
          include_agent_output: true
```

`complete_stage` removes every control character except line feeds and tabs from the summary and stores the rest as written, at most 4000 characters.
Omnigrex also computes, when it accepts the summary, a copy without the deployment's credentials: the model provider credentials, the subscription redactor's values, and the repository credentials of the declaring Turn, each replaced by `[REDACTED]`.
Omnigrex stores the summary as written only in PostgreSQL and its backups; logs show only the redacted copy.

`complete_stage` also takes an optional `output`, the Stage output: a long text such as a plan or a report, which any outcome may carry and an outcome of kind `plan_published` needs.
An output over 60,000 bytes of UTF-8 is rejected with the reason, and so is one that would not fit in a comment that an action of the declared outcome posts, or in the body of an Issue whose description such an action writes or replaces, also while the Work Item has no Linked Issue, so the agent shortens it and declares again in the same Turn; Omnigrex never cuts an output.
Omnigrex removes the output's control characters except line feeds and tabs, records it with the declaration, which never changes, and computes its redacted copy as it does the summary's.
An output of only whitespace counts as no output.
Declaring the recorded outcome again returns the recorded declaration, but a new declaration of it with another summary or output is refused, since nothing would record or publish the new text.
Logs never show the output.

`github_comment` takes its text alone, or an object with the text and the options below.

| Member | Contract |
| --- | --- |
| `text` | Required, 1 to 4096 characters: the comment's own text, posted as written |
| `include_agent_output` | Appends the agent's output: the outcome's Stage output when it has one, and otherwise its summary, in an agent Stage's outcome actions, or in `on_handoff` those of the `blocked` declaration that caused the Human Handoff |
| `include_handoff_cause` | In `on_handoff` only: appends an explanation of the Human Handoff's cause and its detail, such as the Stage whose budget was used up or the action that failed |
| `redact` | Optional, default `true`: the appended agent text is the redacted copy; `false` publishes it as written |

Omnigrex posts the [notice of every Human Handoff](work-item-conversation.md#mirroring-to-the-linked-issue) itself, with its cause and the agent's output, so a `github_comment` in `on_handoff` is only for something to say beside it.
`include_agent_output` is valid in an agent Stage's outcome actions and in `on_handoff`, `include_handoff_cause` only in `on_handoff`, and `redact` only beside one of them.
A `github_checks`, `github_merge`, or `repository_publish` outcome, `on_start`, `on_limit_exhausted`, and `on_cancel` have no agent output, and a Definition that asks for it there is rejected.
An `omnigrex_event` action in an agent Stage's outcome actions carries the outcome's summary and Stage output to the prompt of the Stage it activates, redacted unless the action sets the sibling member `redact: false`, as in `{omnigrex_event: proposal.published, redact: false}`; it takes `redact` nowhere else.

The comment appends the explanation, the quoted detail, and the agent output after its text.
A summary is appended as Markdown quoted line by line: an `@` that would mention a person or a team is broken with a zero-width space, a line that would read as an `/omnigrex` command is escaped, `&` and `<` are escaped, so the text forms no HTML, and control characters are removed.
A Stage output is appended whole as ordinary Markdown, not quoted, so its headings, lists, and code blocks render, and code keeps its text as written.
A mention in it stays live only for the Issue's human participants, in whatever case it spells their login: the Issue's author, its assignees, and the GitHub Users who commented on it.
Every other `@` that might mention a person, a team, or a bot is broken with a zero-width space wherever it stands, code included, and so is a team mention that starts with a participant's login, or a login that GitHub might read as longer, as in `@alice&#45;x`.
An `@` written as an HTML character reference, such as `&#64;`, counts as an `@`, and an `@` after a letter or digit, as in an email address, is left as written, since GitHub mentions nobody there.
Every line of the output, code included, that would read as an `/omnigrex` command is escaped, every HTML comment that would read as an Omnigrex marker is removed, and control characters are removed.
Other HTML comments are removed outside code, an unterminated one to the end of the output.
Omnigrex closes a top-level fenced code block that the output leaves open, so the comment's hidden marker normally stays hidden; after some outputs that mix code with HTML or lists GitHub may still show it, which is cosmetic, since no safety depends on it.
An output that renders empty, such as one made only of an HTML comment, is replaced by the summary.
A comment with a Stage output is never cut: `complete_stage` rejects an output that would not fit, and an action whose output still does not fit fails.
Any other comment whose body with its hidden Omnigrex marker would exceed 65536 bytes, which keeps it within GitHub's limit of 65536 characters, is cut and ends with a notice that Omnigrex truncated it.

`work_item_description_update` replaces the whole description of the Work Item, as in the [planned-development Workflow](../repository-owners/planning-workflow.md).

```yaml
actions:
  - work_item_description_update: {include_agent_output: true}
```

It takes the members of `github_comment`, but its `text` is optional, so `{include_agent_output: true}` makes the description the Stage output alone, or, when the declaration has no output or one that would show nothing, such as only an HTML comment, the summary quoted.
It must write something: an object without `text` sets `include_agent_output` or `include_handoff_cause`, and an empty description, such as the agent output in `on_handoff` after a Human Handoff that no declaration caused, leaves the description as it is.
It may stand wherever `github_comment` may, with the same rules for `include_agent_output`, `include_handoff_cause`, `redact`, and `ignore_failure`, but it takes no `on`.
Omnigrex keeps every description as a revision with its author, so what the action replaces, such as an edit that a person made while the agent worked, stays in the Work Item's history.
An edit after it wins, as after any other revision, also when a retry of the action follows.
The Work Item needs no Linked Issue.
One that it has follows through [mirroring](work-item-conversation.md#mirroring-to-the-linked-issue), which renders the description like a Stage output in a comment, so nothing waits for GitHub, and a write that GitHub refuses shows as a failure on the Work Item instead of a Human Handoff.
`complete_stage` sizes a Stage output under it as under a comment, less 4,096 bytes that are kept free for the marked block, and rejects one that would not fit, also without a Linked Issue.
With `redact: false` the Work Item holds the agent's text as written, while its Issue never gets the deployment's credentials.
Two exceptions change that text in the Work Item too: a quoted summary or Human Handoff detail has its mentions broken and its HTML shown as text, and a text in which this would hide a credential from the redaction is stored without the credential.

`work_item_create` creates a Work Item in the same repository, on which no Workflow runs until a person starts one.
It takes the members of `github_comment` except `on`, may stand wherever `github_comment` may, and, like `work_item_description_update`, its `text` is optional but it must write something.
It also takes `title_prefix`, literal text of 1 to 64 characters before the title of the Work Item it comes from, and `labels`, the labels of the new Work Item's Linked Issue.
The description is the action's text and the appended agent output, sized and redacted as under `work_item_description_update`, and the title is cut at 256 characters.
A retry of the action finds the Work Item that it created.
It gets [an Issue of its own](started-work-items.md#the-issue-of-a-created-work-item) when the Work Item it comes from has one.
See [Adopt new-Issue planning](../repository-owners/new-issue-planning.md).
