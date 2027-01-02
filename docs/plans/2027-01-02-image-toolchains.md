# W-15 development-image implementation

The authoritative published plan and human answers are in [W-15](https://github.com/jozala/omnigrex/issues/457).
This repository delivery outline preserves its phased dependency rather than treating a checkout-built bootstrap as production adoption.

1. Land the generic bootstrap diagnostics separately through W-16 / [#461](https://github.com/jozala/omnigrex/pull/461).
2. Qualify the exact candidate on Docker and Microsandbox, then explicitly select it through [#466](https://github.com/jozala/omnigrex/pull/466).
3. Add immutable, digest-pinned target-platform Go and Node distributions to the development image's shared mise installation layout.
   Preserve working-revision fallback, writable reset policy, Pi's absolute runtime Node, and all cache and Participant binding contracts.
4. Extend existing workflow, disposable image, browser/repository, and two-VM qualification paths, without adding a full-suite job or repeating repository suites in the smoke.
   Assert checkout-pin drift rejection, real executable versions and paths, offline matching reuse, independent fallback, reset, safe bootstrap diagnostics, and unchanged qualified runtime resources.
5. Report observed preparation timings and image growth with identities, conditions, and limitations; distinguish tool preparation from total environment startup and root-disk copying.
   Full suites and existing backend qualification remain CI gates, not duplicated local Developer runs.
6. After merge, retain the exact published development digest's qualification and release-readiness evidence.
   Promote the qualified environment artifact through a separate reviewed repository change and operator provisioning/preflight.
   Updating the running install is separate from this Change Proposal and does not rebind retained Participants.

The [development-image guide](../contributors/development-image.md) owns supported maintenance and qualification instructions.
The [toolchain decision](../decisions/2027-01-02-image-local-repository-toolchains.md) records the image-size tradeoff without changing historical retention policy.
