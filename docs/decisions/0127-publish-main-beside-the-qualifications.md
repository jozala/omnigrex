---
status: Accepted; amends 0018 and 0036
date: 2026-12-28
decision-makers: [Mariusz]
---
# Publish main beside the qualifications

This amends the publication gates of [decision 0018](0018-gate-pi-publication-on-both-backend-deployments.md) and [decision 0036](0036-aggregate-parallel-ci-qualification.md).

## Context

`main` should reach `release-candidate` in less than 30 minutes, but it took 30 to 34.
The qualifications took 14 to 16 minutes of that.
Publication and the smokes of the published images took the other 16 to 19, because `publish` waited for `check`.
The published images do not depend on a result of the qualifications.

## Decision

On `main`, `publish` starts at once, beside the qualifications, and the three smokes follow it.
`release-candidate` requires `check` as well as `publish` and the smokes.
A run on `main` may therefore use up to nine large jobs at once, while a Pull Request keeps its limit of six.

## Rationale

The slower of the two parts now decides the time of the run, instead of their sum.
Publishing early but holding the smokes back until `check` passes would save only about 6 minutes, the time of `publish`.
Faster tests alone would bring less, because publication and the smokes take more than half of the time.
A commit reaches `main` only after its Pull Request passed `check`, so a commit that fails afterwards is rare.

## Consequences

The registry can contain `sha-<commit>` images of a commit that failed `check`.
Such a tag was never a recommendation: only the `release-candidate` evidence is, and a release verifies that `check` succeeded in the same run and attempt.
The development smoke uploads its environment as unqualified, and `release-candidate` publishes it as the `development-environment` artifact, so that artifact still implies passed tests.
When a qualification fails on `main`, **Re-run failed jobs** no longer leads to a release candidate, because `publish` belongs to the earlier attempt.
It fails closed, and **Re-run all jobs** is needed, as after a failed smoke.
A run that fails `check` still spends the time of publication and the smokes.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Manual product releases](0054-manual-product-releases.md).
- [Release publication](../contributors/releases.md#select-an-exact-candidate).
