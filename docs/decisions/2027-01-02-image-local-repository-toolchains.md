---
status: Accepted
date: 2027-01-02
decision-makers: [Mariusz, Implementation agent]
---
# Reuse immutable image-local repository toolchains

## Context
The request for W-15 reports repeated distribution extraction into bind-mounted writable storage as a substantial part of Agent Turn startup.
The installation attachment is deliberately reset every Turn and hides installations baked at that attachment path.
Working-revision pins must remain authoritative, and Pi's absolute runtime Node is independently qualified.

## Decision
Include the root `mise.toml` Go and Node distributions in the development image's root-owned, read-only `/usr/local/share/mise/installs/<tool>/<version>` directories.
Use mise's native shared-install discovery without a wrapper, startup copy, global version override, or retained writable installation.
A matching pin reuses its image distribution; a different pin installs in the existing disposable writable directory independently for each tool.
Keep Pi's `/usr/local/bin/node` unchanged.

Mariusz's answer A1 to R1 on W-15 includes bootstrap source logging and phased Pi-bundle qualification and selection before completion.
The specific shared layout and test fixtures are implementation choices, not separate human approvals.
The bootstrap prerequisite is tracked by W-16 and selection by Pull Request #466.

## Rationale
Retaining writable installations would help later Turns but not first Turns and would change cleanup policy.
A per-Turn copy would preserve the expensive per-file attachment writes.
Image-local distributions instead trade a larger root image and root-disk preparation cost for avoiding repeated download and extraction on matching pins.
Qualification must measure that tradeoff rather than assume a net saving from estimated disk-copy costs.

## Consequences
Pin bumps must update digest-pinned target-platform distribution stages and qualify the resulting image against checkout-supplied expectations.
Offline matching-pin checks and controlled fallback fixtures cover reuse and independent installation without weakening production verification.
Publication, qualification, repository promotion, and live-install adoption remain separate steps; no retained Participant is rebound.

## Links
- [W-15 request and A1](https://github.com/jozala/omnigrex/issues/457)
- [Bootstrap prerequisite](https://github.com/jozala/omnigrex/pull/461)
- [Qualified Pi selection](https://github.com/jozala/omnigrex/pull/466)
- [Working-revision tools](0009-pin-participant-images-and-use-working-revision-tools.md)
- [Immutable environment bindings](0012-qualify-repository-environments-without-rebinding-sessions.md)
- [Image-local module source](0026-use-an-image-local-go-module-source.md)
- [Explicit Pi selection](0064-select-production-pi-bundle-explicitly.md)
