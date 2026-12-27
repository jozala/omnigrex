# Command reference

[Reference](README.md) · [Operator guide](../operators/README.md)

The image entry point runs the orchestrator without a subcommand.
Use `/usr/local/bin/omnigrex` inside the selected deployment service for operational commands.
Preserve the exact `COMPOSE_FILE` and mounts.
Unknown commands and invalid arguments return exit code 2.

## doctor

```sh
docker compose exec orchestrator /usr/local/bin/omnigrex doctor --repository OWNER/REPOSITORY
```

`--repository` is required; positional arguments are rejected.
Exit codes are 0 for all-pass, 1 for prerequisite failure, and 2 for invalid arguments.
Independent checks report `PASS`/`FAIL` lines; a check that passes with a notice prints `PASS <check>: <notice>`.
See [preflight effects and limits](../operators/health-and-diagnostics.md#repository-preflight).

## healthcheck

The Compose healthcheck invokes `omnigrex healthcheck` using `OMNIGREX_HEALTHCHECK_URL`.
The default is `http://127.0.0.1:8080/readyz`.
The HTTP client budget is readiness timeout plus five seconds; align the outer Compose timeout using [health settings](../operators/health-and-diagnostics.md#liveness-and-readiness).
It returns 0 on success and nonzero on configuration, request, or response failure.

## auth

```sh
docker compose exec orchestrator /usr/local/bin/omnigrex auth login
docker compose exec orchestrator /usr/local/bin/omnigrex auth login --new-account
docker compose exec orchestrator /usr/local/bin/omnigrex auth status
docker compose exec orchestrator /usr/local/bin/omnigrex auth logout
docker compose exec orchestrator /usr/local/bin/omnigrex auth unblock
```

Authentication commands load only the authentication mode and credential-root settings.
They use the running orchestrator's private administrative socket, or acquire exclusive offline ownership if the orchestrator is absent.
`login` supports browser callback and manual full-redirect completion with a ten-minute attempt lifetime.
`--new-account` registers a different account/workspace through ordinary login, without an active-Turn barrier.
`status` prints safe JSON, including mode, verified identity, login/storage availability, and independent authentication/quota blocks.
`logout` removes local tokens and reports whether remote revocation was confirmed.
`unblock` clears only the durable quota block for another attempt; it performs no model prompt and resumes no Work Item.
Exit codes are 0 for command success, 1 for operational failure, and 2 for invalid arguments/configuration.
See the authoritative [authentication procedure](../operators/provider-authentication.md).

## state export and state restore

Both require `--participant` with the exact Agent Participant UUID.
`state export` streams a checksummed archive to stdout; `state restore` reads it from stdin.
They operate offline under writer/collection barriers and use a ten-minute deadline.
Never run them against active retained state.

Use the complete [export procedure](../operators/backup.md#supplemental-session-exports) and [restore procedure](../operators/restore.md#restore-a-supplemental-session-export), including staging and matching ledger requirements.
Participant-only archives are supplemental and omit PostgreSQL/protected captures.

## workflow-schema

```sh
docker compose exec orchestrator /usr/local/bin/omnigrex workflow-schema > workflow-definition.schema.json
```

Writes the published JSON Schema (draft 2020-12) of Workflow Definition format version 1 to standard output.
The coordinator validates every `.omnigrex/workflows/<name>.yaml` against this same schema, generated from the same registries, so the two cannot drift.
It reads no configuration and takes no arguments; it returns 0 on success and 2 for any argument.

## pi-diagnostic

The [source-checkout procedure](../contributors/runtime-qualification.md#pi-protocol-diagnostic) builds and provisions the disposable image before running this command.

| Flag | Contract |
| --- | --- |
| `--image` | Required exact local image ID or registry digest, already available |
| `--backend` | `docker` (default) or `microsandbox` |
| `--arch` | `amd64` (default) or `arm64` Linux guest |
| `--configuration` | Exercise owned configuration and authenticated fixture MCP |
| `--reviewer` | Verify Reviewer restrictions; requires `--configuration` |
| `--sessions` | Exercise disposable Session coordination |
| `--namespace` | Diagnostic ownership namespace; backend-specific default |
| `--microsandbox-home` | Private native cache/inventory, default `/tmp/msb-pi` |
| `--microsandbox-executable` | Default `/usr/local/bin/msb` |
| `--microsandbox-firmware` | Default `/usr/local/lib/libkrunfw.so.5.6.1` |

It accepts fixture authority rather than real provider credentials and creates no Workflow.
Use separate diagnostic storage, not protected Participant state.

## Development tasks

Mise tasks are development entry points, not installed administrative commands.
See [testing](../contributors/testing.md) and [mise.toml](../../mise.toml) for exact task definitions and required host capabilities.

## Work Item collaboration commands

On the first nonblank line of a new comment on the Work Item's Issue, use `/omnigrex answer R3`, `/omnigrex amend A7`, or `/omnigrex steer`, followed by natural-language content.
Use the actual permanent short reference from the conversation; missing targets are never inferred from the current round.
The configurable coordinator admits these commands only while the Work Item has an active Attempt.
A command on a Work Item without one, by an actor below repository write permission, or by a bot or GitHub App is ignored without an acknowledgment.
An answer addresses the agent that asked its round, an amendment the agent of the input it amends, and steering the agent of the active Stage.
Input for the agent of the active Stage is queued only while that Stage can pause for human input, has declared no other outcome, and is not finishing; otherwise it is not queued, and the acknowledgment says why.
Input for any other agent is queued and delivered when that agent next runs on the Work Item.
Once the Change Proposal was merged, no input is queued for any agent, and the acknowledgment says so.
There are no built-in planning or delivery commands: the shipped templates declare their own [actions](repository-configuration.md#declared-actions), such as `/omnigrex implement` of the [planned-development Workflow](../repository-owners/planning-workflow.md) and `/omnigrex dispatch` of the [milestone Workflow](../repository-owners/deliver-a-milestone.md); [Commands and labels](../users/commands.md) lists every command and label of the shipped templates.
These commands do not recover Human Handoff; adding `omnigrex:run` to the Issue or to the Work Item's Change Proposal does, as [resume](repository-configuration.md#resume-and-reactivation) describes.
On a pull request, these commands are ignored without an acknowledgment, because they work only on the Issue.
A Work Item without a Linked Issue takes no command at all, also not on its pull request.

A first nonblank line that is exactly `/omnigrex <name>`, with a lowercase name of letters, digits, and inner hyphens of at most 32 characters other than `answer`, `amend`, and `steer`, is a trigger command when a Stage of the Work Item's Workflow [declares the action](repository-configuration.md#declared-actions) of that name.
On the Issue and on the Work Item's current Change Proposal, it activates that Stage when its author has repository write permission, and is otherwise ignored without an acknowledgment.
A command that lacks the text that its action requires, or whose Stage needs an open Change Proposal when there is none, activates nothing, and Omnigrex explains why on the Issue.
Once the latest Attempt ended, a command whose action does not name that state in `reactivates` is ignored without an acknowledgment, as [resume and reactivation](repository-configuration.md#resume-and-reactivation) describes.
A Side Pull Request, which a [publish Stage](repository-configuration.md#publish-stage-repository_publish-stages) opens, is never the Change Proposal: a trigger command on it activates no Stage, and `omnigrex:run` on it resumes nothing, so use the Issue for both.
Any other `/omnigrex` command line on the Issue, an undeclared `/omnigrex <name>` included, receives feedback that names the supported collaboration commands and lists every declared action of the Work Item's Workflow with the Stage it runs and its description; on a pull request it is ignored without feedback.
See [clarification and steering](../users/clarification.md) for partial answers, immutable history, acknowledgment identifiers, rejections, and waiting behavior.

## Agent collaboration history

Developer, Reviewer, Planner, and Dispatcher can call the scoped read capability `get_collaboration_record`.
Its `collection` is `human_input`, `human_input_history`, `clarification_history`, or `assessment_history`; `index` is zero-based and `offset` defaults to zero.
The Turn's prompt states how many human inputs were delivered to it.
When all records of the collections together exceed 96 KiB, the prompt gives only that number, and `get_collaboration_record` returns the records.
Otherwise it lists each input; an answer has its round and the questions it answers, which are all questions of the round for one text, whether the text settles them or not.
For an answer to single questions, it lists only the answered ones there and then names the questions that the answer leaves open.
For an amendment, it names the input that is amended and lists no question as answered; when the amended answer was one to single questions, it names those that this answer left open.
The `body` of a record is the text of the input.
When a person answered single questions of a round instead of the whole round with one text, it names each answered question with the label of the chosen option and what the person wrote, and then the questions that the answer leaves open, whose IDs the record also holds in `open_questions`.
Single questions are answered [in Omnigrex itself](repository-configuration.md#acting-in-omnigrex-itself); an answer on GitHub is always one text.
In that `body`, every question ID, label, and text stands in quotes with backslash escapes, such as `\\d` for `\d`, so undo the escapes before you use one.
An amendment of such an answer is a record of its own with free text, and the answer that it amends stays as it was given.
A `clarification_history` record holds its questions with their `options`, each with `id` and `label`, and the ID of the `recommended` one.
Every delivered `human_input` record must be retrieved and assessed before the Stage declares an outcome; older history is available as needed.
Each result contains JSON-text `content`, `record_sha256`, `index`, and `total`, with `next_offset` for another chunk of the same record or `next_index` for the next record.
Concatenate content chunks verbatim before parsing the record; offsets count Unicode characters in that encoded JSON text, not bytes in the original answer.
Follow `next_offset` from offset zero and keep one `record_sha256` across the chunks of a record; a changed fingerprint requires restarting that record.
For retrieval-only pending input, frozen assignment is not delivery: every canonical chunk of every batch record must be successfully recorded by the scoped read ledger before handoff is admitted.
Failed reads, duplicate chunks, and retrieval of only the final chunk do not clear that fence.
Unread input is carried to the retained Session's next Turn if execution ends early; successful reads do not reset budgets or interpret the contents.
Neither retrieval nor command acceptance resolves questions or grants implementation authorization.

### Interpretation recovery evidence

`resolve_clarification` requires a nonempty batch of interpretations.
Each recorded interpretation carries an orchestrator-owned `origin_operation_id`, identifying its durable mutation reservation rather than the agent's operation label or a GitHub artifact.
The orchestrator records this origin atomically with the interpretation; agents cannot supply it in resolution arguments.
Recovery requires matching origin, Work Item, Participant, round, and the complete requested interpretation batch.
An identical historical interpretation from another operation is not proof that a cancelled or uncertain operation applied its effect.
Earlier unattributed interpretations remain history but cannot establish operation-specific recovery proof.


`assess_human_input` records each delivered input's explanation and `changed`, `unchanged`, `uncertain`, or exact-confirmation `confirmed` disposition, with immutable evidence IDs and optional natural-correction links.
Every delivered input must be assessed before a Role completes work, and unresolved material uncertainty remains blocking outside the current question frontier.
Assessment effects, including confirmation invalidation, are bound to their exact reservation; identical historical content from another operation is not recovery proof.
Human-facing references do not replace internal reconciliation identities.

## Agent plan reads

Developer, Reviewer, Planner, and Dispatcher can call the read tool `get_plan`, which returns the Work Item's plan revisions and the [Pinned plans](repository-configuration.md#pinned-plans-and-get_plan) it was started under.

## `omnigrex image-maintenance`

Bounded, read-only native image protection inventory for Microsandbox deployments.
Options: `--limit N` (default 1000, range 1-10000), repeatable `--pin EXACT_REGISTRY_IMAGE` (maximum 1000), and `--json`.
`--apply` is recognized but always refuses with exit 1 before resource access because safe native GC is unqualified.
Exit 0 reports successful inventory production, not complete provenance or freed space; exit 1 reports configuration/binding/access failure or refused apply; exit 2 reports invalid arguments.
See [native maintenance](../operators/retention.md#native-image-maintenance-inventory) for prerequisites, incomplete results and the tracked dependency.
