---
status: Accepted
date: 2026-12-28
decision-makers: [Mariusz]
---
# Let only pull requests reuse what main compiled

## Context

Every CI run compiled the same Go packages in several jobs and the same patched `agentd` for the Microsandbox backend, which alone takes more than three minutes.
Sharing the compiled files saves this work, but files that a Pull Request can supply could also reach a release, or hide that the Pull Request does not build.

## Decision

A run on `main` uploads two artifacts after its tests pass: the Go build and module caches of `docker-check`, and the compiled `agentd` of `microsandbox`.
Only Pull Requests reuse them, only in the qualification jobs, and only when GitHub records that a run on `main` of this repository made them, from a commit that is on `main`.
A Pull Request reuses `agentd` only when `Dockerfile.microsandbox` and the files in `agent/microsandbox/` are the same as on `main`; otherwise it compiles and tests `agentd` itself.
Runs on `main` reuse nothing, and neither do the jobs that publish or smoke-test a release.
The CI and release workflows use no GitHub Actions cache and set `cache-mode: none`, so GitHub refuses one that a later change adds by accident.
Tests still run every time, because CI runs them with `-count=1`.
A newer push to a Pull Request cancels its older CI run; a run on `main` is never cancelled.

## Rationale

Go checks the content of every input before it reuses a compiled package, so a changed package is always compiled again.
`agentd` has no such check, so the name of its artifact covers all of its sources.
A GitHub Actions cache would need less code, but it does not say which run saved it, and GitHub searches the caches of a Pull Request before those of `main`.
A Pull Request could save its own `agentd` in one push, revert that change, and pass with it later; a check for such caches can be avoided with a well-timed save or a partial re-run.
Saving Docker's build layers would cover more, but the Docker installation of the GitHub runners cannot export them, and another image store changes the image identifiers that the Pi fixtures use.
Publishing `agentd` as an image of its own would also speed up `main`, but it adds an image to release and to keep.

## Consequences

`main` stays the slower, independent proof that everything builds from its sources.
The first Pull Requests after a change of these sources take longer, until a run on `main` has uploaded the new artifact.
When `main` has no run for a week, its Go artifact expires and Pull Requests compile everything themselves.
A run on `main` does not fail when it cannot upload an artifact, because only Pull Requests need it.
`TestCIUsesNoCache`, `TestCIReusesOnlyWhatMainCompiled`, and `TestReuseFromMainAcceptsOnlyArtifactsOfMain` enforce these rules.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Aggregate CI qualification](0036-aggregate-parallel-ci-qualification.md).
- [Contributor testing guide](../contributors/testing.md#release-evidence).
