# Storage collection and image inventory

[Operator guide](README.md) · [Manage retained data and capacity](retention.md)

## Complete Participant storage collection

Collection covers Participant-local mise installations, dependency and build caches, orphan Turn scratch, and workspace and publication copies, in addition to protected Sessions, restore staging, native logs, and captures.
It runs automatically after the retention's deadline, and cannot be revoked once it is authorized.
Missing paths succeed, but unknown ownership, aliases, unexpected mounts, foreign owners, cancellation, inaccessible paths and resource-budget exhaustion prevent completion.
Collection uses bounded no-follow traversal and repairs only owned directory permissions.
Host preparation, publication and initialization writers share physical exclusion with collection, including inherited locks in trusted Git subprocesses.
Never run two orchestrator versions on the same volumes.
The backing filesystem must provide shared advisory file locks, Linux mount-identity reporting and atomic no-replace directory renames, and the orchestrator must own the configured directories.
The installation-owned `.participant-storage-locks` control files intentionally remain; never delete or replace them while an orchestrator or Git child might be using them.
Do not manually recreate old-Participant directories after collection begins.
New Participants use different identities.

Look for `Participant storage collection` records with `agent_participant_id`, `category`, `status`, `reason`, `allocated_bytes_observed_removed` and `measurement`, and the separate retained-state outcome.
Allocated bytes are observations of deleted directory blocks and last file links, not apparent sparse sizes or a guarantee of physical release.
Shared extents, external hardlinks and open handles can delay or prevent physical reclamation; retained-state byte measurement is explicitly unavailable.
A partial result is never proof of full collection.
Transient failures use existing collection retries; an authorized collection continues after its retries are exhausted without a Human Handoff of its own, and only a new Attempt that waits for it moves to Human Handoff, as [Session retention](retention.md#session-retention) describes.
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
So unused image data in the native cache is not reclaimed automatically.
