---
status: Accepted; amends 2027-01-01-bound-bootstrap-diagnostics
date: 2027-01-01
decision-makers: [jozala, Implementation agent]
---
# Recognize image tools in shared mise installations

## Context
The image-tool layout required by W-15 places Go and Node under `/usr/local/share/mise/installs/<tool>/<version>`.
These executables can be selected by repository activation without appearing on the bootstrap PATH.
Comparing only with the bootstrap PATH therefore reports `unknown` for recognized image tools.

## Decision
Classify a resolved active executable as `image` when it matches the image's bootstrap PATH executable or resides inside `/usr/local/share/mise/installs`.
Otherwise retain `turn_install` for resolved executables inside the freshly replaced per-Turn installation folder after successful installation, and `unknown` for other locations.
Check directory-component containment on the resolved executable, not its original symlink or a string prefix.
Do not follow an installation-folder symlink to extend its classification to an unrelated location.
Classify Go and Node independently, allowing an image Go toolchain and a Turn-installed Node toolchain together.

## Rationale
The shared folder is an image installation location, not evidence that a tool was installed for the current Turn.
Treating every activated tool as Turn-installed would misreport reused image tools, while recognizing only bootstrap PATH tools would omit the shared layout.
Resolved-target containment excludes escaping links and similarly prefixed sibling folders.

## Consequences
The record schema, version probing, privacy filters, forwarding limits, and missing-tool behavior remain unchanged.
This changes diagnostic classification only; it neither installs shared tools nor modifies the development image or retained Participant bindings.

## Links
- [Human review specifying the shared layout](https://github.com/jozala/omnigrex/pull/461#pullrequestreview-6583998346)
- [Bootstrap diagnostics decision](2027-01-01-bound-bootstrap-diagnostics.md)
- [Operator source definitions](../operators/observability.md#turn-startup-durations)
