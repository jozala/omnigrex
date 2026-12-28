---
status: accepted
date: 2026-12-28
decision-makers: [Mariusz]
---
# Let only pull requests reuse what main compiled

## Context

Every CI run compiled the same Go packages in several jobs and the same patched `agentd` for the Microsandbox backend, which alone takes more than three minutes.
A shared cache saves this work, but a cache that a Pull Request can fill could also carry its content into a release.

## Decision

A run on `main` saves two caches after its checks pass: the Go build and module caches of `docker-check`, and the compiled `agentd` of `microsandbox`.
Only Pull Requests restore them, and only in the qualification jobs.
A Pull Request reuses `agentd` only when `Dockerfile.microsandbox` and the files in `agent/microsandbox/` are the same as on `main`; otherwise it compiles and tests `agentd` itself.
Runs on `main` restore nothing, and the jobs that publish or smoke-test a release use no cache at all.
The CI and release workflows set `cache-mode: none`, so GitHub refuses cache access to every job that does not declare it.
The required `check` job, which runs after every restore, fails a Pull Request whose merge ref, head branch, or base branch other than `main` holds any cache, because GitHub could have restored that one.
Tests still run every time, because CI runs them with `-count=1`.
A newer push to a Pull Request cancels its older CI run; a run on `main` is never cancelled.

## Rationale

Go checks the content of every input before it reuses a compiled package, so a changed package is always compiled again.
`agentd` has no such check, so its key covers all of its sources and there is no fallback to an older key.
A key does not prove who saved a cache, and GitHub searches the caches of a Pull Request before those of `main`.
A Pull Request that changed the workflow for one push could therefore reuse its own `agentd` later, with nothing left to see in its diff.
Saving Docker's build layers would cover more, but the Docker installation of the GitHub runners cannot export them, and another image store changes the image identifiers that the Pi fixtures use.
Publishing `agentd` as an image of its own would also speed up `main`, but it adds an artifact to release and to keep.

## Consequences

`main` stays the slower, independent proof that everything builds from its sources.
The first Pull Requests after a change of these sources take longer, until a run on `main` has saved the new cache.
A new cache needs the same split, which `TestCICachesFlowOnlyFromMainToPullRequests` enforces.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Aggregate CI qualification](0036-aggregate-parallel-ci-qualification.md).
- [Contributor testing guide](../contributors/testing.md#release-evidence).
