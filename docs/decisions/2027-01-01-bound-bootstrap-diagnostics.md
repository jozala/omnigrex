---
status: Accepted; amends 2026-12-31-log-startup-phases; amended by 2027-01-01-recognize-shared-mise-tools
date: 2027-01-01
decision-makers: [jozala, Implementation agent]
---
# Bound bootstrap diagnostics and report active tools

## Context
The human review of W-16 requires active Go and Node versions and their image-versus-Turn source as a prerequisite for W-15.
Guest stderr remains untrusted, and a Runtime Process can continue writing after bootstrap.
The original phase instrumentation needs no extra commands, but versions require limited additional observation.

## Decision
After successful setup, emit one sanitized Go and Node record each through the existing guest diagnostic channel.
Resolve executables using the activated PATH, compare canonical targets with the image's bootstrap PATH, and otherwise recognize tools under the freshly replaced mise installation directory after a successful install command.
Use `unknown` independently for unresolved sources and unavailable versions; installation-command success alone does not establish a tool's source.
Probe versions without runtime credentials or loaders, outside the checkout, with Go auto-download and persistent Go environment settings disabled.
Share one one-second deadline across the probes, cap each captured stdout at 128 bytes, discard stderr, and retain only restricted version identifiers.
Forward at most nine validated phase records, stopping at scratch removal or a failed phase, plus one record per tool for the Runtime Process lifetime.
Do not change the development image or rebind retained Participants.

## Rationale
Mise output and arbitrary executable paths can contain repository text or credentials, so forwarding them is not acceptable.
Inferring versions from requested configuration can misreport the active executable.
Best-effort probes add bounded observation without making optional tools a readiness requirement or triggering another installation.
Lifetime forwarding limits prevent unlimited guest-generated records while preserving independent delivery of timings and tool diagnostics.

## Consequences
The probes add small subprocess overhead; their duration is visible as `tool_diagnostics`.
Version evidence describes the PATH-selected executable rather than later Go toolchain switching.
Guest claims remain diagnostic, not trusted installation attestations, and new records require a newly built and qualified Pi bundle.

## Later changes
[Shared mise tool recognition](2027-01-01-recognize-shared-mise-tools.md) extends `source=image` to resolved executables inside `/usr/local/share/mise/installs`, even when they are not on the bootstrap PATH.
Source classification follows directory boundaries and rejects links escaping installation folders unless their targets independently qualify as another recognized source.

## Links
- [Human review requesting these diagnostics](https://github.com/jozala/omnigrex/pull/461#pullrequestreview-6583741152)
- [Original phase-logging decision](2026-12-31-log-startup-phases.md)
- [Pinned images and working-revision tools](0009-pin-participant-images-and-use-working-revision-tools.md)
- [Operator queries and limitations](../operators/observability.md#turn-startup-durations)
