# Manage retained data and capacity

[Operator guide](README.md) · [Documentation hub](../README.md)

Omnigrex keeps the Agent Sessions of a closed Work Item for 30 days, and then removes them with their storage.
The history in PostgreSQL stays.

```mermaid
stateDiagram-v2
  state "Retention scheduled" as scheduled
  [*] --> Open
  Open --> scheduled: closed
  scheduled --> Open: reopened, and work starts again
  scheduled --> Collected: 30 days after the closure
```

| What | How long it stays |
| --- | --- |
| Agent Sessions, workspaces, caches, and native logs of a Work Item | Until the retention after its closure ends |
| Work Items, conversations, plans, and usage | Forever |
| Agent Images in the backend's cache | Omnigrex never removes them; [the image inventory](storage-maintenance.md#native-image-maintenance-inventory) lists those that are still needed |

## Session retention

Closing a Work Item, which people do in the UI or by closing its Linked Issue, and Omnigrex [after a merge](../reference/merge-stage.md#closing-after-a-merge), ends it: Omnigrex cancels its ACTIVE Attempt, stops its running Turn, and schedules the retention of the Work Item's Participants and Agent Sessions.
Collection starts after `OMNIGREX_PARTICIPANT_RETENTION_DURATION`, 30 days (`720h`) by default, counted from the closure.
While a Turn of the Work Item is still settling, scheduling is retried every minute until it succeeds.
Reopening the Work Item leaves it dormant and keeps the retention scheduled, so collection still happens if nobody starts work again.
Resuming the reopened Work Item, starting a Workflow on it, or a reactivating trigger starts its next Attempt, whose first effect cancels the retention before any Turn, so the Attempt continues in the same Participants and Sessions.
Closing the Work Item again before that cancellation was tried schedules no second retention: the first one stays scheduled.
Once the cancellation was tried, it may have taken effect, so it runs to its end, and the closure's retention is scheduled after it.
A retention is scheduled only while the Work Item has a live Participant and no retention is live: after a cancellation that failed for good, the first retention stays in place, and after collection removed every Participant, nothing is left to retain.
A live Participant is one that the platform holds: a Turn of it was submitted, and collection has not removed it.
A Participant that the next Attempt starts in place of a collected one is not live until its first Turn is submitted, so closing the Work Item before then schedules no retention.

A cancellation that failed for good is taken to have left the first retention in place, because the coordinator cannot read the platform's retention state.
If that cancellation in fact took effect and only its response was lost, the Work Item has no retention: its Participants and Sessions are never collected, and their storage leaks, though nothing is ever collected early.
Only the Work Item's next Attempt, whose own cancellation succeeds, lets a later closure schedule the retention again; reopening and closing it without starting an Attempt schedules none.
You can see the case in the orchestrator log as `an effect of a Work Item failed for good` with `kind=release_retention`, and, unless the Work Item had been closed again, as the Attempt's Human Handoff with cause `EFFECT_FAILED`; resume the work to start the next Attempt.

Physical collection is irrevocable once started.
Once collection has been authorized, the cancellation is retried with backoff until the collection finished, and the next Attempt then runs each collected Participant's Agent Profile as a new Participant with a fresh Agent Session.
A collection that outlasts the cancellation's retries moves the Attempt to Human Handoff with cause `EFFECT_FAILED` before any Turn, and a person resumes it once the collection finished.
Prior operational history remains in PostgreSQL.
Session retention never removes a Work Item's coordinator records: its plan revisions and the [Pinned plans](../reference/started-work-items.md#pinned-plans-and-get_plan) of its Started Work Items stay as long as those records, and Omnigrex has no plan-specific retention.
The [conversation](../reference/work-item-conversation.md) of a Work Item is kept forever.
Protected Workspace Captures are collected with their Participant rather than Turn scratch or live workspace caches.
Host-local [Microsandbox native log archives](microsandbox-logs.md) follow this same Participant retention authorization and are collected with Session data.
Their retention countdown starts when the Work Item is closed, not after an individual Turn finishes or a Change Proposal becomes ready.
There is no separate log retention setting or size quota; monitor disk capacity because complete logs can contain substantial primary-execution output.

## Protect images and bindings

Keep every digest referenced by active or retained Sessions available until corresponding state is collected.
That includes repository-specific environment images, not just the current deployment golden image.
Keep exact registry artifacts readable for native verification and flat-image materialization.
Warm native verification reuses validated persistent registry documents without network requests, but cache misses, flat-image materialization, and guest pulls may still require registry access.
The [document cache](backends.md#provision-exact-images) is reproducible evidence, not protected Session data.

Runtime state binds backend family, contract version, and complete storage namespace when the installation first composes.
Changing those bindings later fails instead of attaching different data.
A missing initialized Participant state directory fails availability and launch checks; it must not start an empty conversation store.
Restore matching state using the coordinated [restore procedure](restore.md).
Do not prune a protected image or rebind a Participant to bypass readiness failures.

## Agent Turn memory

Set `OMNIGREX_AGENT_TURN_MEMORY_MIB` to a positive MiB value in the deployment `.env`.
The supplied Compose stacks default to 1024 MiB, while the binary's unset fallback is 512 MiB.
Recreate the orchestrator and run doctor after changing the setting:

```sh
docker compose up -d --force-recreate orchestrator
```

New Turns and runtime probes use the new allocation; running environments are not resized.
This setting does not change existing immutable Runtime Profile bindings or require a database reset.
At concurrency two, the bundle default permits up to 2 GiB across execution environments, in addition to VMM overhead and host services.

## Tool-cache monitoring

Repository [tool paths](../repository-owners/tool-paths-and-caches.md) have no per-Participant disk quota, like workspace storage.
Monitor backing storage separately from memory capacity.
The background cache monitor measures only Participant assignment-lifecycle caches, stored under `assignment-<ID>` prefixes.

`OMNIGREX_ASSIGNMENT_TOOL_CACHE_POLL_INTERVAL` defaults to `5m`.
`OMNIGREX_ASSIGNMENT_TOOL_CACHE_WARNING_MIB` defaults to `1024` MiB.
At the threshold it logs `agent_participant_id`, `size_bytes`, and `threshold_bytes` once per unchanged size.
Warnings never block Turns, enforce a quota, or change retention/cleanup behavior.

Measurement counts allocated blocks, including directories, read-only across bounded resumable scans.
At most four active scans retain 32 directory handles and 8192 hardlink identities each.
Collection, cache replacement, fatal error, completion, and shutdown release handles.
Unreadable/unsafe entries and depth or hardlink limits produce partial measurements, which cannot clear warnings based on a below-threshold partial sum.
Use the warning to investigate growth rather than deleting active cache directories manually.
