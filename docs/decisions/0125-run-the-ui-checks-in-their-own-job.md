---
status: accepted
date: 2026-12-28
decision-makers: [Claude Code, delegated by Mariusz]
---
# Run the UI checks in their own job

## Context

Since [decision 0124](0124-run-the-unit-tests-once-in-the-development-image.md), `docker-check` ran its work in four groups side by side, and one of them was the UI's checks and browser suite.
Alone on a machine the browser suite takes about 2.3 minutes; beside the image builds and the database tests it took 4 to 6.
In two trial runs, five tests that open many pages ran out of Playwright's 30 seconds.
A Pull Request should be green in less than 15 minutes, and a CI run may use at most six large jobs, the sixth only as the last resort.

## Decision

A job named `ui` builds the UI, runs its checks, and runs its browser suites.
It follows the same rules as the other qualifications: `check` requires it, and only Pull Requests that change nothing but documentation or website sources skip it.
`docker-check` keeps three groups: the Go checks, the database tests, and the tests that start containers.

## Rationale

Starting the browser suite after the builds and the database tests also made it reliable in three trials.
It then slowed the Pi tests beside it, and `docker-check` still took 13 to 15 minutes on a Pull Request.
Longer time limits for the browser tests would hide a slow page and would not make the job faster.
The browser suite needs no Docker and none of the images, so nothing ties it to `docker-check`.

## Consequences

A run uses six large jobs, which is the limit, so the next split has to replace one of them.
A broken page shows after a few minutes instead of at the end of the slowest job.
The UI is built twice, because `docker-check` embeds it into Omnigrex; that takes a few seconds.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Aggregate CI qualification](0036-aggregate-parallel-ci-qualification.md).
- [Contributor testing guide](../contributors/testing.md#release-evidence).
