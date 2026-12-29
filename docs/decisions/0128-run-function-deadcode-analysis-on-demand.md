---
status: accepted
date: 2026-12-29
decision-makers: [jozala]
---
# Run function-level dead-code analysis on demand locally

## Context

Installing `deadcode` through mise compiles it before every Agent Turn, including planning and review Turns that rarely need it.
The analysis itself is expensive in a resource-limited development environment, while Pull Request CI already runs it.
The same gate also checks package reachability and production imports of test support using only `go list`.

## Decision

Do not install `deadcode` with `mise install` or run function-level analysis in `mise run check`.
Keep the package checks in the normal local gate.
Run the full gate in Pull Request CI and through the opt-in `mise run deadcode` task, compiling the analyzer on demand with `go run`.
Share one version pin through the gate script, and continue caching its module graph in the development image's Go proxy.

## Rationale

Keeping eager installation would charge every Turn for a tool it may never use.
Removing the whole gate locally would also lose inexpensive package checks.
Keeping the modules in the image avoids downloading those modules during on-demand compilation.
The [image-local proxy policy](0026-use-an-image-local-go-module-source.md) still applies: checksum lookups are separate and may require network access.

## Consequences

An unused function can pass the local gate and require a `ci_fix` Turn after CI reports it.
This deliberately trades earlier function-level feedback for shorter startup and local checks; CI remains the pre-merge gate.
This is a first step for the broader startup-cost work, not a replacement for it.

## Links

- [W-7 Linked Issue](https://github.com/jozala/omnigrex/issues/434).
- [Broader startup-cost work](https://github.com/jozala/omnigrex/issues/433).
- [Contributor testing guide](../contributors/testing.md).
