---
status: Accepted; amends 0036
date: 2026-12-22
decision-makers: [Mariusz]
---
# Skip code qualification for documentation and website Pull Requests

## Context

Every Pull Request ran `docker-check`, `development-qualification`, and the KVM `microsandbox` job, which take about 45 minutes on three runners, even when it changed only Markdown or website sources.
Documentation-only Pull Requests are common, including the Side Pull Requests that publish milestone plans ([0101](0101-publish-omnigrex-held-plans-through-side-pull-requests.md)).
The Website workflow already builds and tests every change under `website/`.
The required `check` context must keep reporting, and publication must still follow every qualification ([0036](0036-aggregate-parallel-ci-qualification.md)).

## Decision

A `changes` job classifies each Pull Request from its merge commit against the first parent.
Code qualification is not required when every changed path is Markdown or an image under `docs/`, a root Markdown file other than `THIRD_PARTY_NOTICES.md`, or a file under `website/` other than Go source and the Website workflow's change detector.
For such a Pull Request the three qualifications are skipped and a `non-code-qualification` job runs the unit suite, the link check inside the qualification images' build context, the workflow contract tests, and two integration tests that read these paths; the Website workflow runs the third.
`check` accepts either all three qualifications passing with `non-code-qualification` skipped, or, only for a Pull Request, `non-code-qualification` passing with the three skipped.
Pushes to `main` and manual runs always run full qualification.

## Rationale

An allowlist fails closed: a new file type or directory gets full qualification until someone decides otherwise.
Workflow-level `paths-ignore` was rejected because a skipped workflow never reports `check`, so branch protection would block these Pull Requests.
Running the whole unit suite keeps any unit test that reads these paths covered without a list to maintain.
Diffing the merge commit, refusing any other checkout, and ignoring renames stop code changes hiding behind a final commit or a move.
Keeping `main` on full qualification preserves published images and release evidence for every merged commit.

## Consequences

These Pull Requests finish in minutes.
A new integration test that reads `docs/` or `website/` must run in `non-code-qualification` or the Website workflow; a contract test fails if a test the job names no longer exists.
Website sources rely on the Website workflow building every change under `website/`, so its change detector keeps code qualification.
Markdown elsewhere, such as Agent Profiles and embedded agent instructions, still gets full qualification.

## Links

- [Contributor testing and release evidence](../contributors/testing.md#release-evidence).
- Amends [0036: Aggregate independent CI qualification behind the existing required check](0036-aggregate-parallel-ci-qualification.md).
