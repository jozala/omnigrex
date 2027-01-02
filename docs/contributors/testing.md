# Choose the right verification gate

[Contributor guide](README.md) · [Runtime qualification](runtime-qualification.md)

## Normal local work

```sh
mise run check
```

This runs formatting checks, `go vet`, package reachability and test-support isolation, race-enabled unit tests, the [checks of the UI](development.md#work-on-the-ui), Compose validation, and repository-local documentation links.
Run the narrowest relevant tests during implementation, then this gate for code changes.
Use `mise run docs-check` for documentation links, anchors, and decision-record validation.
Use `mise run docs-site-check` for the Astro/Starlight build and generated-site checks.
Use `mise exec -- go test -race ./.github/workflows` for the website and application CI contracts, which are not included by `go test ./...` because the directory is hidden.
See [mise.toml](../../mise.toml) for the exact executable commands.

Tests live in the package whose code they specify.
Fixtures shared by the MCP gateway, GitHub capability provider, and clarification tests live in `internal/mcp/mcptest`, which only tests import.
The package check exempts that package from production reachability and fails if any production package imports it.
Function-level dead-code analysis runs in Pull Request CI, not in `mise run check`.
Run `mise run deadcode` to compile the pinned analyzer on demand and check locally; both use the version in `scripts/deadcode.sh`.
The development image caches the analyzer's modules in its local Go proxy; checksum lookups may still need network access, as described in the [image-local proxy decision](../decisions/0026-use-an-image-local-go-module-source.md).
An unused function left by a local check is therefore reported by CI.

### Agents run by Omnigrex

The [Omnigrex verification exception](../../AGENTS.md#omnigrex-run-versus-external-agents) replaces the full local gate for Omnigrex-run Developers, including `review_fix`, `ci_fix`, and `resolve_conflict`.
Run format and lint for affected sources and tests of the changed packages, including the browser specs covering changed UI behavior.
For example, for a Go package change, replace the package below with the changed packages:

```sh
mise run format-check
mise run lint
mise exec -- sh scripts/go-test.sh -race ./internal/coordinator
```

In a fresh workspace, the first lint and the first race test can each take several minutes, even when the tests themselves are short.
If you set a timeout for these shell commands, allow about 10 minutes.

For UI changes, install the pinned packages with `mise run ui-install`, then run the relevant checks and unit test files, for example:

```sh
cd ui
npm run check:client
npm run check:types
npm run check:lint
node --test tests/changed-behavior.test.ts
```

Replace the illustrative test filename with the files covering the changed behavior.
Also build with `mise run ui-build`, ensure the pinned browser is installed with `cd ui && PLAYWRIGHT_BROWSERS_PATH=0 npx playwright install --only-shell chromium`, and run the relevant browser specs, for example from `ui/`:

```sh
PLAYWRIGHT_BROWSERS_PATH=0 npx playwright test browser/readingEdges.spec.ts
```

For a changed cross-page flow, select its spec with `--config playwright.program.config.ts` instead.
Do not substitute the full `ui-check` or `test-ui-browser` task for these focused checks.
For Docker-backed changes, select the affected integration packages or tests after preparing their fixtures, rather than running the full `test-integration` task.
In `ci_fix`, rerun the tests that failed in CI plus format and lint, not all suites.
For a Turn that only merges the base branch named by the Stage (such as `main`), verify that the merge is clean and run format and lint; run focused tests only if resolving a conflict changed code.
Review the complete diff, publish, and promptly declare `published` without waiting for CI or a full local suite.
Name the checks left to CI in the PR and Stage outcome summary; they are not missing local evidence or blockers.
A passing CI check covering a required command on the published commit satisfies acceptance criteria requiring it to pass, including `mise run check`.
The CI Stage waits without an agent and starts `ci_fix` if a check fails.
External agents and other contributors keep the normal local gate.

## Browser suites of the UI

```sh
mise run test-ui-browser
```

This builds the UI and drives it with Playwright, in two suites, in the Chromium that the pinned Playwright version names.
The task downloads that browser into `ui/node_modules` and needs no Docker and no deployment; the second suite needs Go.
The [development image](development-image.md) supplies Chromium's system libraries, so the non-root agent does not need `playwright install-deps`, root access, or an `LD_LIBRARY_PATH` override.
On other Linux machines, install the system libraries once; on Debian and Ubuntu use `cd ui && sudo env "PATH=$PATH" npx playwright install-deps chromium`.
`mise run test-ui-browser-launch` checks only that the pinned headless Chromium launches, executes page JavaScript, and renders a screenshot without root privileges.
Image qualification runs that smoke check rather than installing system packages at test time.
The pages have the Content Security Policy that Omnigrex sends, from `internal/ui/content-security-policy.txt`, and a page that breaks it fails its test.

### The pages alone

The tests in `ui/browser/` answer the API themselves, with fixtures that have the types of the generated client.
`ui/browser/api.ts` holds the shared `test`, which fails when the page raises an error or asks the API for something that the test does not answer.
`ui/browser/events.ts` extends it with an event stream that the test plays, for the pages that update by themselves; the other tests leave the stream without an answer on purpose, so they show that a page works without it.
With that stream, the test controls the clock of the page, so it does not wait for the pauses that the page makes between two reads.
`events.changed` lets such a pause go by before it tells of a change, and `readsOf(page).passes` lets time go by while the page gets its answers; use it to show that nothing more is read, and not `waitForTimeout`.
What the orchestrator answers is not their subject: the second suite, the scenarios, and the deployment smoke cover it.
Put here what one page does, such as a refusal, an empty list, or a text that is too long, and show each case once per page.
Test the variants of a rule, a calculation, or a text in `ui/tests/`, which calls the functions of `ui/src` without a browser; if the logic is inside a component, move it into a function first.
The browser suite grows with every page, and it can become the slowest part of a Pull Request's checks.

### The program behind the pages

The suite in `ui/program/` uses the built UI over Omnigrex itself, from an empty Home page to a merged Change Proposal.
Its configuration, `ui/playwright.program.config.ts`, starts the Go test `TestServesTheUIToABrowser` of `internal/scenario/configurabletarget`, which serves the UI over a fake Code Host and scripted agents at `127.0.0.1:4197`.
That test has the build tag `browser`, so `go test ./...` leaves it out.
Put here only what a person does across several pages, because a run takes longer and its failures say less.

To run one suite after a build with `mise run ui-build`, in `ui/`:

```sh
PLAYWRIGHT_BROWSERS_PATH=0 npx playwright test
PLAYWRIGHT_BROWSERS_PATH=0 npx playwright test --config playwright.program.config.ts
```

## Docker-backed integration

```sh
mise run test-integration
```

This builds the Pi image and checks doctor, Docker runtime, PostgreSQL/store/migrations, deployment, and scenario behavior with Docker-backed fixtures.
Use Docker Engine or Docker Desktop with enough capacity and network access for fixture images.

The executable documentation examples can be checked independently:

```sh
mise exec -- go test ./internal/deployment -run TestPiOperatorRestoreRequiresConfirmedNativeAbsence -count=1
mise exec -- go test -tags=integration ./internal/deployment -run TestPiOperatorExamplesPreserveComposeSelection -count=1
```

The restore test uses stub commands and temporary data.
The Compose example test renders the documented selections without deploying or changing protected state.
The Docker-backed gate exercises the orchestrator image check described in [source builds](development.md#docker-orchestrator-package-policy).

## Execution platform and gateway contracts

The [execution platform and generic MCP gateway](architecture.md#execution-platform-and-workflow-coordination) are specified by suites that run in the existing gates; no extra command is needed.
`mise run check` runs the import-graph dependency rules in `internal/runtime/execution/*dependencies_test.go`, the memory test coordinator in `internal/turnexecution`, which drives the real platform and gateway over the memory bindings, and the memory runs of the shared conformance suites in `internal/store/turn_platform_conformance_test.go` and `internal/store/mcp_ledger_conformance_test.go`.
`mise run test-integration` runs the same conformance suites against the PostgreSQL bindings (`*_conformance_integration_test.go`) and the result protocol boundary scenarios in `internal/store/live_result_*`, `recovery_result_*`, and `turn_requests_integration_test.go`.
The Pi gates drive the real platform and Pi runtime on PostgreSQL through the coordinator, composed as `cmd/omnigrex` composes it: the same MCP tool set (`githubprovider.Capabilities`), the production execution binding (`store.CoordinatorExecutions`), and its one result route.
`internal/store/testdata/pi-gate-assertion-map.md` records where each gate assertion lives.
`internal/store/migrations` pins the clean schema baseline and verifies that startup refuses a database with the migration history of an earlier baseline.
Conformance proves matching port behavior, not PostgreSQL isolation, which stays covered by the store integration suites.
When a dependency rule fails, move the dependency behind a port bound by composition rather than widening the rule.

## Scenario driver

The scenario driver in `internal/scenario` plays scenarios against a target and asserts only their effects: the fake GitHub projection, its ordered mutation log, and Turn admissions.
It is test support; production code never imports it, which `scripts/deadcode.sh` and the package's guard test enforce.
Its `memory` target runs in `mise run check` without Docker or PostgreSQL.
Every top-level test in `internal/scenario/configurabletarget` runs in parallel, which `TestEveryTestRunsInParallel` enforces, because each test owns its fake GitHub, scripted agent, and PostgreSQL database.
`scripts/test-postgres-scenarios.sh` runs the scenarios on PostgreSQL, for `mise run test-integration` and for CI.
It skips the in-memory runs, because the unit tests run all of them, which `TestIntegrationFilesRunOnPostgresAlone` ensures.
CI runs it on two machines: `first` runs the tests that match a pattern, and `rest` runs all others.
When one half gets much slower than the other, change the pattern in the script.
The goldens in `internal/scenario/testdata/baseline/` are a recorded reference of the development Workflow, and `DIVERGENCES.md` there lists the reviewed differences that the coordinator may show against them.
Golden transcripts live in each scenario package's `testdata/baseline/`; after reviewing an intended change, rewrite them with `go test ./<package> -run <Test> -scenario.update`.

## Investigate test duration

The PR `docker-check` job captures the database, container, and Pi protocol test commands with `go test -json -count=1`.
It preserves readable test progress and test failures, publishes a job summary, and uploads the `check-test-timings` artifact for seven days, including available evidence after failure.
The two `postgres-scenarios` jobs do the same for the scenarios, in the `scenario-test-timings-first` and `scenario-test-timings-rest` artifacts.
An interrupted or unstarted command is reported as incomplete, not as zero time.
Missing, null, or negative terminal-event durations also make the capture incomplete; their costs are `null` in JSON and unavailable in Markdown, while an explicit zero remains a valid measurement.
An unfinished command's wall time is likewise `null`, and a measured wall time remains available even when test-event data is incomplete.
Observed packages and named tests must have terminal events; output alone does not establish a complete test execution.

To measure the store suite locally after preparing the [Docker integration prerequisites](#docker-backed-integration):

```sh
mise exec -- go build -o bin/test-timings ./scripts/test-timings
mise exec -- bin/test-timings run coverage/test-timings integration -- sh scripts/go-test.sh -p 1 -race -tags=integration -count=1 -json -timeout 30m ./internal/store
mise exec -- bin/test-timings report coverage/test-timings integration
```

Use a fresh output directory for each comparison, or remove only that comparison's old timing files first.
Each capture writes `<label>.events.jsonl` and `<label>.run.json`; reporting writes `summary.md` and `summary.json`.
The JSON summary includes all completed test results and fixture samples, while the Markdown tables show the slowest twenty entries per category.
The runner expects a JSON-producing Go test command and returns its failing exit code; malformed capture output also fails an otherwise successful command.

Ordinary store integration fixtures lazily share one PostgreSQL process per test-binary invocation, but each fixture gets a distinct database.
`startPostgres` gives an empty one, on which the store runs its migrations; use it for a test of migrations or of the first start of a store.
`startMigratedPostgres`, which `openCleanStore` and `openPhaseFiveStores` use, gives a copy of a template that the migrations fill once per test binary; see [decision 0121](../decisions/0121-let-store-tests-copy-a-migrated-database.md).
No tables are shared, and no rollback-only isolation replaces a test's own database.
Test cleanup drops only its database, including any leaked connections, and `TestMain` removes the owned shared container after all tests finish.
Dedicated startup/password and concurrent-migration tests, the fresh/existing migration probes, and the separate migration-engine package retain fresh PostgreSQL processes.
The shared server retains filesystem hardening and normal durability settings; bounded WAL/checkpoint settings keep repeated fixture creation within its disposable tmpfs budget.
Store tests run in parallel, one per CPU, which `TestEveryTestRunsInParallel` enforces; it also names the few that must run alone, and why.
More parallel tests than CPUs make the suite slower, and at four per CPU tests with short leases begin to fail.
The tmpfs budget leaves room for the databases of the parallel store and PostgreSQL scenario tests.
The scenario driver's PostgreSQL target copies each target's database from a migrated template in the same way.

Store integration fixtures log PostgreSQL container startup, port discovery, readiness polling, removal, isolated database creation/drop, and each writable `store.Open` call.
Reports count container-start attempts separately from per-database creation attempts so process reuse is visible.
Internal fixture phases from nested helper subprocesses are not merged into the parent command's phase counts, although their runtime remains included in the owning test's duration.
Fixture identifiers are process-local counters, and timing records contain no connection strings, passwords, SQL parameters, or error messages.
Raw Go test output still has the same sensitivity as ordinary CI logs and must not contain real credentials.
Fresh and already-migrated schema probes measure `migrations.Run` separately and verify the resulting migration history.
The `store_open` phase includes connection setup and migration handling; probe results do not establish the migration share of every store initialization.

Phase statistics report sample count, errors, total measured work, median, and nearest-rank p95.
Parent test durations include their subtests, and concurrent package or phase totals are not elapsed wall time.
Command wall time includes compilation and execution, but not preceding image builds.
Docker-contained Workflow, recovery, upgrade, deployment, and development-image gates are outside this capture scope, as are individual SQL operations and unfinished fixture phases.
Do not subtract these samples from wall time and label the remainder as test-body time.

## Complete backend qualification

```sh
mise run test-docker-integration
OMNIGREX_MICROSANDBOX_KVM_GID=<host-kvm-group> mise run test-microsandbox
```

The Microsandbox gate requires a Linux/amd64 Docker host with usable KVM.
On that host, obtain the group with `stat -c '%g' /dev/kvm`.
From macOS, use an existing authorized remote `DOCKER_HOST=ssh://USER@HOST` and that host's numeric KVM group.
Most source gates transfer fixtures over stdin rather than mounting client-side files.
Image-only deployment smoke must run on the daemon host because Compose secrets are host files.
The Microsandbox gate has two parts that run one after the other, and the test groups of a part run side by side.
In CI trials each part left 12 GB of a 16 GB machine free.
On a smaller host, `MISE_JOBS=1 mise run test-microsandbox` runs the groups one after another too.

| Focus | Docker task | Microsandbox task |
| --- | --- | --- |
| Runtime/storage/resources | `test-integration` | `test-microsandbox-integration` |
| Pi protocol/configuration/Sessions | `test-pi-integration` | `test-pi-microsandbox-integration` |
| Controlled Turns through the coordinator | `test-pi-workflow` | `test-pi-microsandbox-workflow` |
| Failure recovery | `test-pi-recovery` | `test-pi-microsandbox-recovery` |
| Upgrade and retained state | `test-pi-upgrade` | `test-pi-microsandbox-upgrade` |
| Image-only deployment | `test-pi-deployment` | `test-pi-microsandbox-deployment` |

`mise run test-compose` delegates to disposable Pi deployment smoke.
Its fixtures use isolated names and remove their own resources; inspect the task/script before running a full-stack gate against a shared host.
The production Compose files retain fixed defaults and are not isolated merely by changing the project name.

Microsandbox test image provisioning uses at most three `msb image pull` attempts, each limited to two minutes, with pauses of 5 and 20 seconds.
The caller's deadline still takes precedence; a complete retry budget is about 6m25s per image, plus bounded process cleanup.
This applies to the Go integration fixtures (including exact upgrade candidates) and the deployment smoke's registry pull, not production provisioning or image verification.
Failed attempts report exit status, elapsed time, timeout state, and the last 4 KiB of output with complete HTTP(S) URLs removed before truncation.
The Go helper omits oversized output lines rather than retaining a potentially unredactable partial URL.
If all attempts fail, inspect that reason and the registry/network rather than rerunning the whole job blindly; downloaded layers remain available to the next provisioning attempt.
Immutable-image verification reports only locally constructed step/reason categories, HTTP status, or timeout, without URLs, credentials, response bodies, or new retries; an existing shared cooldown is reported explicitly.

The native integration gate also runs the bounded catalog longevity/multi-process, coordinated payload, and v0.7.11-to-v0.8.7 catalog migration/backup-recovery regressions.
The gate covers the following:

- `TestNativeCatalogLongevity` runs 16 microVM cycles with idle gaps, 32 independent SDK processes that share the catalog, durable cleanup replay and fencing, and catalog integrity checks.
- `TestNativeCatalogUpgradeAndBackupRecovery` migrates and recovers disposable copies of a catalog.
- `TestNativeStoppedSandboxStaysStopped` checks that a command never leaves a stopped microVM running.
- `TestNativeCoordinatedReleasePayload` checks the actual CLI, firmware, loaded FFI hashes, runtime paths, and the provenance of the patched guest agent.

These are bounded regressions, not a guarantee that they cover every production schedule or outage.
Agents that Omnigrex runs use the focused checks above and leave full backend qualification, including native evidence, to the CI of the pull request; a `/dev/kvm` in the guest is no permission to run these gates there.

## Live external gates

The GitHub gate performs a Developer App repository-ID read and submits both Reviewer outcomes against a pre-existing Developer App-authored Pull Request.
It can mutate live review state.
Supply the `OMNIGREX_LIVE_GITHUB_*` values listed by the skipped test, using a designated fixture repository and Pull Request, then run:

```sh
mise run test-live-github
```

For a paid provider prompt through the production runner, see [live-provider smoke](runtime-qualification.md#live-provider-smoke).
Live gates are opt-in and separate from deterministic controlled-provider CI.
Never substitute real credentials into ordinary fixture gates.

## Release evidence

CI runs `docker-check`, `postgres-scenarios`, `development-qualification`, and the required Linux/amd64 KVM jobs `microsandbox` and `microsandbox-pi` independently.
The last two run one part of `mise run test-microsandbox` each, because one machine is too slow for both ([decision 0126](../decisions/0126-run-the-microvm-tests-on-two-machines.md)).
Pull Requests reuse the Go packages and the `agentd` that `main` compiled, while runs on `main` build everything from scratch ([decision 0123](../decisions/0123-let-only-pull-requests-reuse-what-main-compiled.md)).
The unit tests run once, in the development image of `development-qualification` ([decision 0124](../decisions/0124-run-the-unit-tests-once-in-the-development-image.md)).
A test that skips there, for example because a tool is missing or too old, must also run by name in `docker-check`.
`docker-check` runs three groups side by side: Go checks, the database tests, and the tests that start containers.
The last group runs one command after another, because Omnigrex recovers every Runtime Process on its Docker host.
A new store test that starts a Runtime Process belongs in `STORE_CONTAINER_TESTS` in `ci.yaml`.
The checks and the browser suite of the UI run in `development-qualification` after the unit tests.
Nothing else may run beside the browser suite, because tests that open many pages can then run out of time.
The stable `check` job preserves the required branch-protection context and requires every qualification.
It succeeds only when all five pass, except as described next.
A Pull Request that changes only documentation or website sources skips those five jobs; see [decision 0105](../decisions/0105-skip-code-qualification-for-documentation-and-website-pull-requests.md).
Such a Pull Request runs `non-code-qualification` instead, and `check` requires that job to pass.
A new integration test that reads `docs/` or `website/` must run in `non-code-qualification` or the Website workflow.
The development job pulls the exact selected golden digest, verifies the cold/offline module source, checks Chromium launch and rendering as the non-root agent without network access, and runs the real development-container unit suite with its resource limits.
To check the dependency contract locally, run `mise exec -- go test -race ./.github/workflows`.
CI runs these tests explicitly because `go test ./...` excludes hidden directories.
They execute the aggregate shell against success, failure, cancellation, skipped, and missing results, and check isolated development-build ordering and failure propagation with disposable stubs.
On `main`, CI publishes the images beside these jobs, and then repeats image-only smoke against the actual published registry digests ([decision 0127](../decisions/0127-publish-main-beside-the-qualifications.md)).
`release-candidate` requires `check`, the publication, and every smoke, so published images alone do not mean that the commit passed its tests.
The development image has additional exact-digest native qualification before repository promotion.
Only after release readiness succeeds does `release-candidate` render backend-specific deployment guidance from verified packaged metadata and the environment that the development smoke tested, and upload that environment as the `development-environment` artifact.
The early publication summary is unqualified build information, not a deployment recommendation.
Passing unit tests or fixture aliases alone does not establish a deployable release.
See [runtime qualification](runtime-qualification.md) and [release publication](releases.md#select-an-exact-candidate).

## Manual release designation

See [release publication](releases.md) for candidate evidence, finite artifact retention, manual alpha publication, and no-rebuild stable promotion.
Run `mise exec -- go test -race ./.github/workflows` explicitly: the hidden-directory suite validates workflow boundaries; ordinary Go release behavior tests live in `scripts/release/` and are included in the normal unit gate.
Product post-publication smoke verifies and extracts the CI deployment archive before testing its Compose files with captured exact digests.

## Clarification and collaboration regressions

The reusable clarification capability and the Work Item collaboration model keep their regressions beside their code in `internal/mcp/clarification`, `internal/collaboration`, and the GitHub conversation renderer in `internal/github`.
Scenario tests cover the two planning templates, and the case `planning-publishes-plan` of `test-pi-workflow` covers a Planner Turn on Pi.
