# Manage retained data and capacity

[Operator guide](README.md) · [Documentation hub](../README.md)

## Session retention

Closing a Work Item, which people do in the UI or by closing its Linked Issue, and Omnigrex [after a merge](../reference/repository-configuration.md#closing-after-a-merge), ends it: the configurable coordinator cancels its ACTIVE Attempt, stops its running Turn, and schedules the retention of the Work Item's Participants and Agent Sessions.
Collection starts after `OMNIGREX_PARTICIPANT_RETENTION_DURATION`, 30 days (`720h`) by default, counted from the closure.
While a Turn of the Work Item is still settling, scheduling is retried every minute until it succeeds.
Reopening the Work Item leaves the Work Item dormant and keeps the retention scheduled, so collection still happens if nobody starts work again.
Resuming the reopened Work Item, starting a Workflow on it, or a reactivating trigger starts its next Attempt, whose first effect cancels the retention before any Turn, so the Attempt continues in the same Participants and Sessions.
Closing the Work Item again before that cancellation was tried schedules no second retention: the first one stays scheduled.
Once the cancellation was tried, it may have taken effect, so it runs to its end, and the closure's retention is scheduled after it.
A retention is scheduled only while the Work Item has a live Participant and no retention is live: after a cancellation that failed for good, the first retention stays in place, and after collection removed every Participant, nothing is left to retain.
A live Participant is one that the platform holds: a Turn of it was submitted, and collection has not removed it.
A Participant that the next Attempt starts in place of a collected one is not live until its first Turn is submitted, so closing the Work Item before then schedules no retention.
The `OMNIGREX_ASSIGNMENT_RETENTION_DURATION` setting is removed and ignored if still set.

A cancellation that failed for good is taken to have left the first retention in place, because the coordinator cannot read the platform's retention state.
If that cancellation in fact took effect and only its response was lost, the Work Item has no retention: its Participants and Sessions are never collected, and their storage leaks, though nothing is ever collected early.
Only the Work Item's next Attempt, whose own cancellation succeeds, lets a later closure schedule the retention again; reopening and closing it without starting an Attempt schedules none.
You can see the case in the orchestrator log as `an effect of a Work Item failed for good` with `kind=release_retention`, and, unless the Work Item had been closed again, as the Attempt's Human Handoff with cause `EFFECT_FAILED`; resume the work to start the next Attempt.

Physical collection is irrevocable once started.
Once collection has been authorized, the cancellation is retried with backoff until the collection finished, and the next Attempt then runs each collected Participant's Agent Profile as a new Participant with a fresh Agent Session.
A collection that outlasts the cancellation's retries moves the Attempt to Human Handoff with cause `EFFECT_FAILED` before any Turn, and a person resumes it once the collection finished.
Prior operational history remains in PostgreSQL.
Session retention never removes a Work Item's coordinator records: its plan revisions and the [Pinned plans](../reference/repository-configuration.md#pinned-plans-and-get_plan) of its Started Work Items stay as long as those records, and Omnigrex has no plan-specific retention.
The [conversation](../reference/repository-configuration.md#the-conversation-of-a-work-item) of a Work Item is kept forever.
Protected Workspace Captures are collected with their Participant rather than Turn scratch or live workspace caches.
Host-local [Microsandbox native log archives](troubleshooting.md#retained-microsandbox-native-logs) follow this same Participant retention authorization and are collected with Session data.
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
The background cache monitor measures only Participant assignment-lifecycle caches, stored under historical `assignment-<ID>` prefixes.

`OMNIGREX_ASSIGNMENT_TOOL_CACHE_POLL_INTERVAL` defaults to `5m`.
`OMNIGREX_ASSIGNMENT_TOOL_CACHE_WARNING_MIB` defaults to `1024` MiB.
At the threshold it logs `agent_participant_id`, `size_bytes`, and `threshold_bytes` once per unchanged size.
Warnings never block Turns, enforce a quota, or change retention/cleanup behavior.

Measurement counts allocated blocks, including directories, read-only across bounded resumable scans.
At most four active scans retain 32 directory handles and 8192 hardlink identities each.
Collection, cache replacement, fatal error, completion, and shutdown release handles.
Unreadable/unsafe entries and depth or hardlink limits produce partial measurements, which cannot clear warnings based on a below-threshold partial sum.
Use the warning to investigate growth rather than deleting active cache directories manually.

## Release evidence

Unreleased CI candidate artifacts expire after 14 days and then cannot be directly designated as an alpha.
Published alpha and stable assets retain the exact deployment payload and evidence needed for promotion, independent of Actions retention.
There is no automatic Release/asset or runtime-image deletion; preserve exact images required by retained Participants.
See [release operations](../contributors/releases.md).

## Complete Participant storage collection

Future collection covers Participant-local mise installations, dependency/build caches, orphan Turn scratch, workspace/publication copies and owned staged/retired copies, in addition to protected Sessions, restore staging, native logs and captures.
See the [storage ownership map](../plans/2026-11-27-participant-storage.md#ownership-map) for configured roots and exclusions.
Already-completed collections are not replayed: historical leftovers remain operator-managed, with no backfill command or startup sweep.
Existing scheduled deadlines, including older 30-day deadlines, are unchanged.

Collection runs automatically after its original deadline under the existing irrevocable authorization.
Missing paths succeed, but unknown ownership, aliases, unexpected mounts, foreign owners, cancellation, inaccessible paths and resource-budget exhaustion prevent completion.
New filesystem categories use bounded no-follow traversal and repair only owned directory permissions.
Host preparation, publication and initialization writers share physical exclusion with collection, including inherited locks in trusted Git subprocesses.
Before enabling this collector, drain and stop every prior-version orchestrator and confirm its host-side Git children have exited.
Deploy the writer and collector changes together on all orchestrators sharing these volumes; do not run mixed versions.
The backing filesystem must provide shared advisory file locks, Linux mount-identity reporting and atomic no-replace directory renames, and the orchestrator must own the configured directories.
The installation-owned `.participant-storage-locks` control files intentionally remain; never delete or replace them while an orchestrator or Git child might be using them.
Do not manually recreate old-Participant directories after collection begins.
New Participants use different identities.

Look for `Participant storage collection` records with `agent_participant_id`, `category`, `status`, `reason`, `allocated_bytes_observed_removed` and `measurement`, and the separate retained-state outcome.
Allocated bytes are observations of deleted directory blocks and last file links, not apparent sparse sizes or a guarantee of physical release.
Shared extents, external hardlinks and open handles can delay or prevent physical reclamation; retained-state byte measurement is explicitly unavailable.
A partial result is never proof of full collection.
Transient failures use existing collection retries; an authorized collection continues after its retries are exhausted without a Human Handoff of its own, and only a new Attempt that waits for it moves to Human Handoff, as described above.
After interruption, resolve permission/ownership/mount problems through the normal operator recovery procedure and let collection continue, rather than editing SQL or marking the generation collected.
Deep owned trees make restart-safe progress by atomically moving a validated subtree to a collision-protected `.collection-<random ID>` name inside the same authorized category before returning a retryable incomplete result.
These checkpoints need no special operator action or in-memory cursor; retries validate and remove them as ordinary category contents.
A checkpoint does not itself reclaim bytes, and collection remains incomplete until every category is absent.
Unknown entries outside authorized categories, ownership/mount failures and unsupported filesystem operations require investigation; do not rename them into a recognized category to bypass ownership validation.

Removed toolchains/caches regenerate only for fresh Participants or during their normal working-revision tool provisioning, potentially requiring registry/package-network access.
Do not prune exact images required by retained Sessions to make space.
Workflow, Participant, Session and collection history remains intentionally retained in PostgreSQL.

## Native image maintenance inventory

Run on the orchestrator with the same deployment configuration and database permissions as normal operation:

```sh
omnigrex image-maintenance --limit 1000
omnigrex image-maintenance --json --limit 1000 --pin registry.example/environment@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
```

Supply each explicitly provisioned or pinned image with another `--pin`; the current deployment image is included automatically.
The command validates the existing backend/namespace binding and reports bounded uncollected Participant image roots, including COLLECTING generations.
It does not open the native image cache, contact a registry, or mutate runtime artifacts.
Normal database initialization/migration prerequisites still apply.
Exit 0 means the inventory command ran, **not** complete native provenance or reclamation.
Read `complete: false`, `apply_supported: false` and every unsupported/incomplete dimension in JSON, or the equivalent text output.
No resource is classified as safe to delete from absence in this inventory.
A limit-exhausted report remains incomplete and all omitted roots remain protected.

`omnigrex image-maintenance --apply` always exits nonzero before resource access with the missing capability reason.
Do not substitute `msb image prune`, force removal, or direct cache-file deletion for that refusal.
The [tracked native GC dependency](../dependencies/microsandbox-safe-image-gc.md) describes the pinned API evidence, required concurrency contract and exact-commit Linux/KVM qualification matrix.
This fallback deliberately does not reclaim the observed orphan flattened blobs.
