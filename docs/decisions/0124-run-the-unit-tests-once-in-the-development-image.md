---
status: Accepted; amends 0036; amended by 0126
date: 2026-12-28
decision-makers: [Mariusz]
---
# Run the unit tests once, in the development image

Its four groups are amended by [decision 0126](0126-run-the-microvm-tests-on-two-machines.md): the UI checks run in `development-qualification`, after the unit tests, and `docker-check` keeps three groups.

## Context

Every CI run executed the unit tests twice: in `docker-check` on the runner, and in `development-qualification` inside the development image.
The second run also proves that the image has every tool that the tests need, so it is the one to keep.
`docker-check` was the slowest job of a Pull Request, although its processors were idle most of the time.

## Decision

Only `development-qualification` runs the unit tests.
Their container gets four CPUs instead of two and tests two packages at a time; its limits of 4 GB of memory and 128 processes stay.
`docker-check` runs by name each test that skips in the development image.
The rest of `docker-check` runs in four groups side by side; the commands that start Runtime Processes stay in one group and run one after another.

## Rationale

A comparison by test name showed one test that passes on the runner and skips in the image: the migration of Git references needs a newer Git than the image has.
Every other unit test passes in both places.
With four packages at a time the suite takes 256 seconds instead of 295, but it leaves less room below the memory limit, and this job is not the slowest one.
Omnigrex recovers every Runtime Process on its Docker host, so a test that recovers them could remove the containers of another test.
Such tests therefore run alone, and only tests that never recover the host run at the same time as others of their package.

## Consequences

A failing unit test shows only in `development-qualification`, and the timing summary of `docker-check` no longer includes the unit tests.
A Pull Request that breaks the development image gets no unit test results until the image works again.
`mise run check` still runs the unit tests locally.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Aggregate CI qualification](0036-aggregate-parallel-ci-qualification.md).
- [Contributor testing guide](../contributors/testing.md#release-evidence).
