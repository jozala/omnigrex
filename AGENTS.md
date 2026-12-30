# AGENTS.md - Working on Omnigrex

Read the minimum repository context needed for the change.

## Read first

- `README.md` - product overview and audience entry points; `CONTRIBUTING.md` and `docs/contributors/` for development and test commands.
- `docs/README.md` - documentation hub, reader responsibilities, and authoritative guide locations.
- `CONTEXT.md` - domain terminology (Work Item, Workflow, Change Proposal, Role, Agent Session, and related terms).
  Use these terms.
- `docs/adr/` - architecture decisions behind the current design.
- `docs/decisions/README.md` - project decisions and existing ADRs; read the decision index with `(cd docs/decisions && grep '^status:' *.md)`.
- `docs/operators/README.md` - deployment, GitHub Apps, secrets, backup/restore, and recovery procedures. Link to the focused procedure; do not copy it here.
- `docs/repository-owners/README.md` and `docs/users/README.md` - repository setup and everyday GitHub use.

## Repository map

- `cmd/omnigrex/` - process entry point.
- `internal/` - Go implementation: `config`, `store`, `coordinator`, `provider/github`, `github`, `turnexecution`, `runtime/`, `mcp`, `collaboration`, `workspace`, `doctor`, `deployment`, plus supporting packages.
- `internal/ui/` - the UI's listener: serves the web application and its REST API.
- `ui/` - the web application (React and TypeScript).
- `api/openapi.yaml` - the contract of the REST API, from which the web application's client is generated.
- `internal/store/migrations/` - forward-only embedded PostgreSQL migrations, starting from one clean baseline.
- `agent/pi/` - common non-root Pi Runtime Process image, owned runner, MCP extension, and qualification fixtures.
- `.omnigrex/team/` - repository Agent Profiles, each with one Workflow Role.
- `compose.yaml`, `Dockerfile`, `mise.toml`, `.env.example` - stack, images, pinned toolchain, and local configuration shape.

## How to work

- When a Work Item or an Issue is assigned, read it with its conversation and the relevant code before changing anything; otherwise follow the task's stated requirements. Keep changes focused accordingly.
- Follow `CONTEXT.md` terms and the ADRs that apply; do not reintroduce rejected alternatives.
- Put any implementation plans or designs you prepare in `docs/plans/`.
- When making or reviewing a consequential product, engineering, operations, Workflow, or architectural decision, load the `omnigrex-decision-records` skill and follow its recording guidance.
- Do not modify `docs/plans/first-iteration.md`; it is an accepted specification.
- Capture implementation failures and regression behavior in tests when possible, rather than adding incident notes or implementation details to accepted specifications.
- When tests are insufficient to explain an operational issue, use focused documentation under a dedicated `docs/` directory with one file per area.

## Test time

A Pull Request should be green in less than 15 minutes, and `main` should reach `release-candidate` in less than 30.
Every test adds time to every later run, so treat its time as part of its cost.

- Prove a behavior once, at the cheapest level that can show it.
  Unit tests are the cheapest, most scenarios run twice (in memory and on PostgreSQL), and browser, container, and microVM tests cost the most.
- Before you add a test, look for one that already covers the behavior, and extend it when that keeps it clear.
- Write a browser test only for what needs a real page.
  Test the variants of a rule, a calculation, or a text in `ui/tests`.
- Do not wait a fixed time in tests: it is bad design, because the test is always slow and still fails on a slow machine.
  Wait for the condition itself with a deadline, or control the clock or the timeout of the code under test.
- Use the shared fixtures of `docs/contributors/testing.md`, such as the migrated database and the controlled page clock.
  Start the deadline of a test after its database or container is ready.
- Do not raise a time limit, add a retry, or run fewer tests in parallel to get a green run; find the cause.
- Do not run a suite in a second CI job or add a large job without a maintainer's approval and a decision record.
- When you add many tests, add a slow one, or change CI, compare the job times with recent runs and give the difference in the Pull Request.

## Verification

- See `CONTRIBUTING.md`, `docs/contributors/testing.md`, and `mise.toml` for exact commands. The normal local gate is:

  ```sh
  mise install
  mise run check
  ```

- Run `mise run check` for every code change, plus the narrowest applicable tests.
  Run `mise run test-integration` when Docker-backed behavior is affected; it needs Docker.
  `mise run test-compose` delegates to disposable Pi deployment smoke with isolated fixture resources; inspect the selected task/script before running full-stack gates on a shared host.

## Secrets and safety

- Keep credentials and deployment secrets (`.env`, `secrets/`, private keys, webhook secrets, provider credentials, compatibility artifacts containing deployment metadata, backups) out of commits and documentation.
- Link to the authoritative procedure under `docs/operators/` for secrets and deployment instead of duplicating values or steps.

## Omnigrex-run versus external agents

- Agents run by Omnigrex must also follow their `.omnigrex/team/` Role instructions and use Omnigrex MCP tools for all GitHub reads and mutations.
- This file stays applicable outside Omnigrex: external agents follow the same read-first, focused-change, and verification discipline with their own GitHub tooling, without duplicating Role profiles or the operator guide.
