---
status: Accepted; supersedes the exact-tip clause of 0047
date: 2026-12-28
decision-makers: [Mariusz]
---
# Verify ancestor-base CI evidence through the shared verifier

## Context

GitHub can retain a Pull Request's test merge after its base branch advances.
Exact-tip-only verification then prevents otherwise complete selected CI evidence from deciding a Stage, and also denies agents access to that merge's diagnostics.
Mariusz confirmed the shared-verifier scope in R1/A1 of [W-2 / Linked Issue #386](https://github.com/jozala/omnigrex/issues/386).

## Decision

Accept the live PR's reported test merge when its exactly two ordered parents are a proven ancestor of the independently observed base tip and the current head.
Keep the exact-tip fast path; otherwise use a bounded comparison of immutable SHAs with validated identities and ancestry relationship.
Reobserve the same PR mapping and base branch after the proof, and grant no alternate commit when verification is unavailable, malformed, or invalidated.
Apply this contract to both CI Stage evidence and each fresh diagnostic read, including continuation authorization.
Keep repository and PR identity, recorded branches, open/unmerged state, current-head, resource, source, attempt, and race fences; queue/group sources remain refused.
Expose the live base tip separately from the merge's actual base parent.
Explain unusable mappings through bounded structured waiting diagnostics in logs and timeout details, without raw provider text.

This supersedes only the exact-current-base-parent clause of [0047](0047-verify-ci-read-provenance.md); its other requirements remain in force.
[0068](0068-qualify-review-admission-and-bound-ci-repair.md), including its configurable-Stage amendments, still governs selection and absolute deadlines.

## Rationale

Exact-tip-only verification rejects valid provenance whenever GitHub retains a merge on an older base.
Trusting PR `base.sha` without independent ancestry verification cannot distinguish lagging metadata from an unrelated or force-pushed base.
A Stage-only exception would make agents unable to inspect evidence that the Stage itself evaluates.

## Consequences

Head and authorized test-merge results retain the same selection, failure, and rerun-supersession rules, including merge-only results.
Unavailable proof remains incomplete evidence, not success or a claim of a merge conflict.
Accepted provenance does not assert testing against the newest base, readiness to merge, or additional mutation authority; independent merge policy remains unchanged.

## Links

- [W-2 / Linked Issue #386, including R1/A1](https://github.com/jozala/omnigrex/issues/386).
