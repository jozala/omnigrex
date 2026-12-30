---
status: Accepted; supersedes 0125; amends 0036 and 0124
date: 2026-12-28
decision-makers: [Claude Code, delegated by Mariusz]
---
# Run the microVM tests on two machines

This supersedes [decision 0125](0125-run-the-ui-checks-in-their-own-job.md), which gave the UI checks a job of their own.

## Context

A Pull Request should be green in less than 15 minutes, and a CI run may use at most six large jobs.
With the UI in its own job, `microsandbox` decided the time of nearly every run: it took 11 to 15 minutes, depending on the processor that GitHub assigned.
Its three groups of tests kept one machine busy, so more groups on the same machine made it slower.
The jobs `ui` and `development-qualification` left their machines idle after 4 and 6 to 9 minutes.

## Decision

The microVM tests run in two jobs.
`microsandbox` runs the backend tests, the upgrade gates, and the deployment test; `microsandbox-pi` runs the Pi adapter, Workflow, and recovery tests.
The UI checks and the browser suite run in `development-qualification`, after the unit tests.
Nothing else runs beside the browser suite, because tests that open many pages can then run out of Playwright's 30 seconds.
`check` requires every job, as before.

## Rationale

In eight trial jobs each part took 9 to 11 minutes with a reused `agentd`, and 9 to 14 minutes when it compiled `agentd` as runs on `main` do.
A split into the backend and everything about Pi was uneven: the Pi part alone took 10 to 17 minutes.
A seventh large job would have kept `ui`, but it breaks the limit that leaves room for other runs.

## Consequences

`docker-check` keeps the three groups of decision 0125.
A failing unit test hides the results of the UI checks until it is fixed.
On `main` both jobs compile `agentd`, because runs on `main` build everything themselves ([decision 0123](0123-let-only-pull-requests-reuse-what-main-compiled.md)).
The evidence of a release names `microsandbox` and `check`, and `check` of the same run and attempt requires `microsandbox-pi`.
A longer list would make the evidence of the published alphas incomplete, and they could no longer become stable releases.
`mise run test-microsandbox` runs both parts one after the other, also when the first one fails.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Aggregate CI qualification](0036-aggregate-parallel-ci-qualification.md).
- [Contributor testing guide](../contributors/testing.md#release-evidence).
