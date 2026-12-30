---
status: Accepted
date: 2026-12-28
decision-makers: [Mariusz]
---
# Check only the environment in the development smoke

## Context

After each publication, `development-smoke-microsandbox` ran `mise run check` and `mise run test-integration` inside a microVM with two CPUs.
Every new product test made the job longer: it took 39 to 67 minutes, and in December it began to exceed its limit of 60 minutes, which blocked the release candidate.
The suites already run in the qualifications before publication, including the full unit suite in the development image.

## Decision

Check in this job only what the published development image shows in a microVM: module sources, nested Docker and Compose, caches and the Pi Session across two environments, and a few named race-enabled tests of file modes, PostgreSQL, and concurrent containers.
Build the job's fixture on the native orchestrator image that the same run published.
Run the job beside the deployment smokes; the release candidate still needs all three.

## Rationale

A higher limit would only postpone the same failure, and splitting the suites over several microVMs would repeat covered tests at a higher price.
Using the published image checks the exact program of the release and saves its second build.

## Consequences

A product test that fails only inside a microVM is no longer found before a release candidate.
CI no longer runs `go vet`, `deadcode`, the UI checks, or a build of the Pi image with the tools of the development image; its other jobs run them with their own tools.
A new capability of the development environment needs its own check in `scripts/qualify-development-guest.sh`.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Aggregate CI qualification](0036-aggregate-parallel-ci-qualification.md).
- [Image-local Go module source](0026-use-an-image-local-go-module-source.md).
- [Domain parent for nested containers](0028-keep-a-domain-parent-for-nested-containers.md).
