# Pi 1.10.0 production-selection evidence

[Runtime qualification](runtime-qualification.md#source-upgrade-and-production-selection) · [Operator upgrades](../operators/upgrades.md#pi-1100-selection)

[Issue #301](https://github.com/jozala/omnigrex/issues/301) delivered the source upgrade and preserved historical package fixture through [PR #306](https://github.com/jozala/omnigrex/pull/306).
[Issue #319](https://github.com/jozala/omnigrex/issues/319) owns the reviewed production-selection change, not installation rollout.
This record distinguishes qualified bundle selection from completed release publication or live adoption.
The selection follows [decision 0064](../decisions/0064-select-production-pi-bundle-explicitly.md); publication authority and main-only safeguards are unchanged.

## Captured candidate and backend receipts

The maintainer supplied the complete candidate and both identical receipt contents in [A1](https://github.com/jozala/omnigrex/issues/319#issuecomment-7948247685), including artifact identities and expiration times.
The agent independently read the successful run/job metadata through the CI tools; artifact contents and availability below are maintainer-supplied, not independent downloads.
The verbatim captured JSON is retained as [`pi-1.10.0-candidate.json`](../../agent/pi/testdata/pi-1.10.0-candidate.json), with SHA-256 `8e673fe01fe52b103c1a458d88c17c338a820216a99dab753a91688977045e59`.
It is not a regenerated inventory from the selection PR checkout or a Session-compatibility artifact.

- Source C and qualification D: `01d370b6e2f92d2490e9e712b9541e6fdc53095f` (they happen to be equal).
- Image: `ghcr.io/jozala/omnigrex/pi@sha256:09940d0f17e37ba0baad1ebe7809cad74688e0dfd2bfaf145a12ae68da20ed6a`, platform `linux/amd64`.
- Pi version: the maintainer pulled that exact digest for Linux/amd64 and read the installed package with the image's own Node; it reported `@earendil-works/pi-coding-agent@1.10.0`.
  The agent independently pulled the same digest, read version `1.10.0` with its Node, and passed the selected qualification script against that image, including Node/mise, all 16 owned-file checksums and locked-package checks.
- Build: [run 51024806119](https://github.com/jozala/omnigrex/actions/runs/51024806119), attempt 1, `workflow_dispatch` on `main`, `pi_mode=build-candidate`, empty `pi_candidate`.
  `check` job `157559212060` and `build-pi-candidate` job `157559332255` succeeded.
- Build artifact: `pi-candidate-build-51024806119-1`, ID `17534099664`, expires `2027-03-22T09:40:53Z`.
- Qualification: [run 51033002263](https://github.com/jozala/omnigrex/actions/runs/51033002263), attempt 1, `workflow_dispatch` on `main`, `pi_mode=qualify-candidate`, with the exact captured JSON.
  Both `qualify-pi-bundle-docker` job `157561698521` and `qualify-pi-bundle-microsandbox` job `157561698578` succeeded; the run concluded successfully.
- Docker receipt: `pi-bundle-docker-51033002263-1`, ID `17536092394`.
- Microsandbox receipt: `pi-bundle-microsandbox-51033002263-1`, ID `17536676353`.
  Both expire `2027-03-22T10:22:26Z` and contain only `candidate.json`, byte-identical to the captured candidate above.

The earlier build dispatch `50945858907` built nothing and is not origin evidence.
PR #327 fixed skipped publication dependencies before the successful build and qualification above.
Mandatory qualification used `OMNIGREX_PI_UPGRADE_MODE=bundle`: retained R1 Sessions restore, replay and continue under their original inventory/image; R2 starts independent fresh Sessions.
The separate explicit Pi 1.4.0 -> 1.10.0 copied-state fixture remains regression evidence only, not a production-admission requirement or permission to rebind Participants.

## Pre-merge validation versus release readiness

The version-2 selection retains C as `source_commit`, D as qualification `commit`, `suite: pi-bundle/v1`, and the actual qualification run, attempt and both job IDs.
The offline `TestPi110SelectionMatchesMaintainerReceipts` regression compares the selection against the captured candidate and runs the production bundle release-readiness verifier using a fixture API transport and those receipt bytes.
This validates receipt matching and provenance handling locally; its synthetic transport is not independent live artifact availability evidence or a claim that `release ready` passed against GitHub.
Generic release tests continue rejecting missing, expired, malformed and mismatched receipts and unsuccessful or mismatched job provenance.
The upgrade-script regression checks that selected-source labels use the selected image's actual package version while the explicit historical fixture still builds Pi 1.4.0 against Pi 1.10.0.

After the selection PR merges, normal main-push product packaging must capture the new selection and both published exact-pair Docker/Microsandbox deployment smokes must succeed.
The normal release-readiness job must retrieve both real backend artifacts and validate successful jobs and the exact digest/platform/source/inventory before release designation.
Missing or expired receipts require requalification of the exact candidate and review of replacement provenance, not guessed IDs, reconstructed inventories, or acceptance of this checked-in evidence copy instead of live receipts.
No post-merge product evidence or live rollout is claimed here.

To use the selection, operators must provision the new Pi and matching qualified repository images through the [coordinated upgrade procedure](../operators/upgrades.md#runtime-profile-image-change), including backup, paused new-work admission, explicit repository-pin promotion and preflight.
Retain all protected historical images and exact ledger contracts until their Participants are collected.
The selection does not migrate Sessions, rebind Participants, delete historical images, or update running installations automatically.
