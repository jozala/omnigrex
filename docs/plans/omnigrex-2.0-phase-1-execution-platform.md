# Omnigrex 2.0: overall direction and phase-one execution-platform extraction, Option B

## Document status and purpose

**Status: implemented on main through delivery slices S1 to S11, and qualified on main on 2026-12-07 (CI run 47725125901 on 85f0311).**
Phase one is qualified, and phase two may start, only when every gate in section 11.6 passes on main, including the Microsandbox gates on the authorized Linux/KVM qualification host.
The delivery record and lifecycle acknowledgment audit are in the [phase-one inventory](omnigrex-2.0-phase-1-inventory.md); the remaining Option B debt is listed in section 13.
Deployment requires the manual [execution platform cutover](../operators/upgrades.md#execution-platform-cutover-precondition).

This document remains the authoritative plan for the extraction, not a description of current behavior; use the [architecture overview](../contributors/architecture.md) and the decision log for that.
The product direction and scope decisions identified as agreed below were confirmed by Mariusz in the planning conversation.
The detailed technical design may be revised when a reviewer identifies a better boundary or a correctness problem.
Implementation was authorized slice by slice under the delivery slices and delivery process in section 10.
Production deployment, release tags, and deletion of existing deployment state are not authorized by this document alone.

**Revision after architectural review: Mariusz approved Option B.**
Phase one extracts durable Agent Turn execution and a generic MCP gateway, but does not rewrite the complete legacy coordinator or make its persistence runnable in memory.
The legacy coordinator remains PostgreSQL-backed behind explicit integration boundaries.
Existing PostgreSQL integration suites plus focused boundary scenarios protect its behavior during the extraction.
Infrastructure-independent testing of the complete coordinator is a requirement for the configurable coordinator in phase two, not the legacy coordinator in phase one.
This explicitly replaces the broader acceptance criterion in the previous revision.

**Second revision after review: Mariusz approved three further reductions.**

- The portable events-in/effects-out scenario driver moves to the start of phase two; phase one keeps only boundary-focused scenarios.
- The execution-result identity is the existing Turn/epoch key; no separate ResultID is threaded through corroboration and revalidation.
- Non-generic MCP tools are grouped into reusable GitHub capability providers and legacy-Workflow tools during the gateway split, rather than one `legacy` package.

A further change followed the phase-two design review:

- The clarification tools (`request_clarification`, `resolve_clarification`, `assess_human_input`, `get_collaboration_record`) and the `internal/collaboration` domain move from the legacy-Workflow group into a reusable clarification group, because the configurable coordinator reuses them (phase-two decision Q26).
  The planning tools (`publish_plan_checkpoint`, `complete_planning`) and the other legacy-only rules stay legacy-Workflow tools.

The immediate review question is: **Does this phase-one extraction provide a sound, independently testable foundation for the intended configurable Workflow coordinator without weakening current safety guarantees or building an unnecessary framework?**

Exploration baseline: commit `dc52d74`.
Source paths below are relative to the repository root.
The originating Omnigrex 2.0 idea is summarized in section 1 and refined in the [phase-two plan](omnigrex-2.0-phase-2-configurable-coordinator.md).
Its example configuration was illustrative, not a correct or accepted configuration specification.

Read this document in full before judging phase one in isolation.
The eventual destination explains why provider-neutral execution contracts and coordinator-independent persistence seams are needed now.

### Terms used in this document

- **Workflow coordinator:** application policy that admits work, interprets outcomes, charges budgets, and chooses actions or continuation.
- **Legacy coordinator:** today's code-defined GitHub Workflow, including coordination policy currently inside Store methods.
- **Configurable coordinator:** the future event-triggered implementation that replaces the legacy coordinator.
- **Execution platform:** the durable technical Agent Turn lifecycle service, separate from Workflow policy.
- **Runtime adapter:** Pi protocol and connection handling, not the execution platform or Workflow coordinator.
- **Turn request:** an idempotent durable request to execute an already-authorized Turn in a specific Participant/Session.
- **Execution-result checkpoint:** immutable technical facts for one Turn/epoch, not a business outcome or permission to release coordination barriers.
- **Result-ready delivery:** a durable job notifying a registered application consumer that a checkpoint can be interpreted.
- **Capability adapter:** a trusted tool/provider implementation with scoped operations, not authority to schedule Workflow continuation.

The phrase “workflow executor” in the original proposal corresponds to the Workflow coordinator.
Do not use “executor” alone to mean both Workflow policy and technical execution.

## 1. Overall destination

### 1.1 Product intent

Omnigrex should coordinate configurable teams of agents rather than offer only one code-defined Developer/Reviewer process.
Workflow Definitions should eventually be configurable at deployment level and from repository-owned configuration.
The configuration should compose supported capabilities, not grant new authority or require arbitrary code execution.

A future Workflow Definition should be able to describe:

- Workflow identity, selection, and activation.
- The kind of entity used as its Work Item identity.
- Named Stages and named Agent Profile bindings.
- Stage inputs and mappings from triggering events or supported data sources.
- Triggers and conditions for Stage activation.
- Structured outcomes, including custom outcome names and agent-facing descriptions.
- Actions associated with lifecycle events and outcomes.
- Autonomous-work limits and scheduling policy.

Exact configuration syntax, precedence, versioning, and the complete supported feature set are not settled.
YAML is a likely authoring format, not a phase-one commitment or an excuse to leave execution semantics implicit.

### 1.2 Independent, event-triggered Stages

**The target is not a mandatory internal Stage-transition graph.**
Mariusz explicitly rejected requiring the engine to connect Stages through internal successor transitions.

Stages should be independently activated by configured events and conditions.
In the first configurable implementation, those integrations can be GitHub-only.
The same architecture should later support GitLab, an Omnigrex UI/API, or other explicitly implemented event and action integrations.

Independent event-triggered Stages do not imply external-only events.
A future definition may use supported internal completion events as well as external integration events, without requiring a built-in Stage-transition graph.

For example:

1. A configured GitHub event activates a planning Stage.
2. Its accepted outcome requests configured GitHub actions.
3. A resulting GitHub event activates a development Stage.

The generic engine must not contain a special rule that planning is followed by development.
It still owns durable activation deduplication, queueing, scheduling, budget accounting, result recording, and action progress.
Those are execution responsibilities, not hardcoded coordination between particular Stages.

GitHub remains an external collaboration and control interface, not the authoritative execution ledger.
Using external events between Stages does not remove the need for durable execution state.
The future engine must handle duplicate delivery, delayed events, uncertain external actions, and stale evidence.
It must also define authorization for agent-generated commands rather than assuming that today's human-command admission rules already permit them.

The configurable coordinator must distinguish concepts currently mixed in the illustrative `triggers` configuration:

- Eligibility or selection of a Workflow.
- An event requesting a Stage activation.
- A condition on current or captured state.
- A correlated join of multiple events or results.

These need defined semantics even if configuration eventually offers shorthand.

### 1.3 Roles, Profiles, Participants, Sessions, and activations

Keep deployment-owned Role Policies authoritative.
They bound capabilities, credential authority, local permissions, execution hardening, and human-control eligibility.
Neither Workflow configuration nor Agent Profile prose may elevate them.

Workflow configuration should eventually select named Agent Profiles for Stages rather than relying on one selected Profile per Role.
Different named Profiles may have the same Role, such as standards and specification reviewers.
Multiple Stages selecting the same Profile can reuse the same durable Participant and Session under the existing identity model.
Creating multiple independent Participants from one identical Profile identity is not a separately agreed requirement.

A Stage definition and one activation of that Stage are different things.
The configurable coordinator needs explicit activation identities so repeated work, inputs, budgets, deduplication, and results are not inferred from a mutable current-Stage field.
One Agent Session must still have only one authorized active writer at a time.

### 1.4 Work Item identity and resources

The agreed target is a stable internal Work Item ID plus a configurable, supported primary identity kind.
Examples are a GitHub Issue, a GitLab Issue, or an Omnigrex-native entity.
Associated resources can include Pull Requests, repositories, branches, documents, and other supported artifacts.

The Workflow Definition chooses a supported identity kind and how incoming events resolve it.
The integration owns validation and canonical identity resolution.
This does not mean each Workflow supplies an arbitrary identity algorithm.

An identity must be appropriately qualified by provider and namespace and should use immutable resource identifiers rather than titles, display numbers alone, or mutable URLs.
Identity is separate from permission.
Resolving a Work Item or associating a resource must not automatically grant access to that resource.

Identity is also separate from execution resources.
An Omnigrex-native Work Item might still use a Git repository and workspace.
A GitLab Work Item must not need a dummy GitHub Issue to execute.

Provider-independent Work Item persistence and resource-association policy belong to a later phase.
Phase one introduces neutral execution contracts while retaining the legacy GitHub-rooted storage model.

### 1.5 Ownership and concurrency

The initial ownership scope remains one owning Workflow per Work Item and Change Proposal.
Running several Definitions concurrently over the same work is not an initial requirement.
It would require additional rules for shared resources, publication ownership, and competing mutations.

Mariusz explicitly accepts serial Stage execution initially.
The eventual configurable coordinator should express that as a scheduling limit rather than as its fundamental aggregate shape.
Accepted activation requests must be durably queued, superseded, or rejected by explicit rules, not silently lost because another Stage is running.

Parallel Stage execution and correlated joins are deferred.
The eventual two-reviewer example needs membership, review-cycle identity, expected revision, cancellation, failure, and stale-result rules.
Two historical review comments or labels are not enough to establish a valid current review pair.

Phase one preserves current serialization.
It does not remove SQL uniqueness constraints or introduce concurrency to demonstrate theoretical extensibility.

### 1.6 Outcomes are not unverified prose

The future language should distinguish orchestrator lifecycle events, agent-selected outcomes, execution failures, cancellation, and budget exhaustion.
For example, `on_start` is clearer than presenting `in_progress` as an agent-selected result.
`Outcomes` is the proposed term for results such as success with findings or clarification needed.

Custom outcome names must not make an agent declaration equivalent to a verified publication, native review, or implementation authorization.
The future structured outcome and evidence contract remains to be designed.
Phase one preserves the existing trusted evidence requirements.

### 1.7 Deliberately unresolved later-phase decisions

Do not silently settle the following during the extraction:

- Exact YAML schema or use of another configuration language.
- Deployment/repository configuration precedence and trusted source revision.
- Workflow Definition versioning, snapshots, and in-flight configuration changes.
- Level-triggered versus event-triggered label semantics.
- Semantic coalescing of several triggers into one activation.
- Supported conditions and expression language.
- Correlation and consumption rules for multi-event joins.
- Custom outcome validation and any generic completion capability.
- Ordering, retry, and partial-failure policy for configured action lists.
- Generic Stage-start limits versus accepted-review limits and infrastructure retries.
- Adoption of an otherwise unassociated human-created Pull Request.
- Planning checkpoints, Issue-description updates, and automatic implementation authorization.
- Multiple simultaneous Workflow owners of one Work Item or Change Proposal.
- Arbitrary new Roles or dynamically loaded integrations.

The illustrative proposal changes some current policies, especially planning-to-development authorization and Issue-description replacement.
Those are potential product changes, not harmless consequences of loading configuration.
The [phase-two plan](omnigrex-2.0-phase-2-configurable-coordinator.md) settles these questions for the first configurable coordinator and defers planning to its own milestone.

## 2. Why extract first

The agreed approach is to separate the legacy coordinator from execution infrastructure before replacing its coordination model.
This allows the configurable coordinator to reuse durable Agent execution, capability mediation, and recovery without inheriting the legacy Stage graph.

The revised extraction must satisfy three complementary tests:

1. Existing PostgreSQL integration suites, extended with focused scenarios for the changed seams, show that the real PostgreSQL-backed legacy coordinator keeps its current behavior on the new boundary.
2. The real execution platform and generic gateway can be exercised by a small non-legacy test coordinator with a trivial capability and without constructing the legacy Workflow graph.
3. Focused platform/gateway repository contracts have conformance tests against memory and PostgreSQL implementations, with the PostgreSQL fixture using legitimate legacy owner records.

The non-legacy memory test proves core logic and contract independence.
It does not prove that the production PostgreSQL schema supports a non-Workflow owner.
That schema remains Workflow-keyed in phase one.

Making the complete legacy coordinator independently runnable in memory would require substantial extraction of policy mixed with SQL across preparation, collaboration, admission, settlement, recovery, and presentation.
That rewrite is deliberately deferred rather than disguised as an implementation detail.
The durable value of phase one is the platform boundary and generic capability infrastructure, not a second persistence implementation of the retiring coordination model.
A portable behavior driver is phase-two work, built against the still-running legacy coordinator once phase two decides which behaviors it deliberately preserves.

A runtime launcher wrapper is insufficient.
If the replacement coordinator must understand Session attachment, MCP drain ordering, ambiguous publication recovery, and backend cleanup to execute a Turn safely, the reusable boundary is still missing.

Even the narrower extraction is a significant lifecycle and gateway refactor, not a small package move or a Pi/Microsandbox rewrite.
It must not become an attempt to build a universal workflow platform in advance.

## 3. Current architecture and reusable foundations

The current system already has:

- A validated code-defined Workflow Definition.
- A pure legacy reducer and extensive domain tests.
- Separate Agent Participants and Stage Assignments.
- Persistent Agent Sessions and immutable Runtime Profile bindings.
- Durable jobs, leases, mutation operation identities, and replay checks.
- Scoped MCP authority and operation-selected GitHub credentials.
- Workspace Capture and publication corroboration.
- Backend-neutral execution contracts and Docker/Microsandbox adapters.

Important references:

| Area | Source |
| --- | --- |
| Current graph and restrictions | `internal/workflow/definition.go`, `internal/workflow/builtin.go` |
| Single-current-Stage model | `internal/workflow/model.go` |
| Profile selection restriction | `internal/agentprofile/catalog.go` |
| Launcher and worker coupling | `internal/agentturn/runtime.go`, `internal/agentturn/execution_worker.go` |
| Runtime preparation receives Stage/Purpose | `internal/runtime/session/turn.go` |
| Pi composes application instructions | `internal/runtime/pi/configuration.go`, `internal/runtime/pi/turn.go` |
| Evidence-based outcomes | `internal/agentturn/outcome_reconciler.go` |
| Reducer embedded in persistence | `internal/store/store.go` |
| Atomic settlement | `internal/store/settlement.go` |
| Scoped gateway and tool dispatch | `internal/mcp/gateway.go`, `internal/mcp/backend.go` |
| Composition | `cmd/omnigrex/main.go` |

Today there is one deployment-wide Definition and no persisted Definition version per Attempt.
The aggregate and database assume one current Stage and one active Turn per Workflow.
Multiple Profiles per Role are discoverable, but production selection requires a singleton.
The database Participant identity is already based on Profile name, not Role.

Workflow interpretation is spread beyond the Definition and reducer.
Persistence methods also invoke the reducer, select continuations, interpret actions, and schedule successors.
Option B leaves this policy inside the legacy coordinator boundary, including its legacy Store methods.
Platform lifecycle entry points must stop invoking that policy implicitly and instead publish technical results to the registered legacy consumer.
This is not a claim that the entire Store or legacy coordinator is neutral.

## 4. Agreed phase-one scope

### Included

- Durable Agent Turn execution boundary.
- Provider-neutral execution/resource/capability representations.
- Explicit legacy launch and result-consumption adapters, retaining PostgreSQL-backed coordination.
- Explicit separation of execution facts from business outcome interpretation.
- Atomic checkpoint publication and durable result-ready delivery.
- Atomic legacy result consumption, applicable Turn finalization, and successor persistence.
- Focused boundary scenarios for live result delivery, live and expired recovery publication, closure or cancellation with a pending result, duplicate delivery, and delivery exhaustion.
- Real platform and generic gateway tests driven by a non-legacy coordinator.
- Conformance tests for the platform/gateway persistence ports actually extracted.
- Existing security, recovery, continuation, and backend qualification.

### Excluded

- A configurable coordinator or YAML parser.
- New trigger types, outcomes, Roles, or Profile-selection behavior.
- Concurrent Stages or fanout/join execution.
- GitLab, a UI, or a REST activation API.
- Provider-independent Work Item storage.
- Arbitrary plugin loading, a message broker, or new microservices.
- A new external workflow dependency such as Temporal.
- Compatibility-only code to continue pre-cutover Workflows or Sessions.
- A runtime-image, Session-format, or backend-storage redesign merely for this extraction.
- Full legacy coordination-policy extraction from SQL.
- A general unit-of-work framework or memory implementation for the whole legacy Store.
- Provider-neutral PostgreSQL owner/Work Item schema or removal of Workflow-wide uniqueness.
- A generic agent-facing outcome-reporting tool.
- A portable, coordinator-independent scenario driver; it is built at the start of phase two.
- Making GitHub capability providers independent of legacy publication and Change Proposal state.

Current GitHub user-facing behavior remains the baseline after the cutover.
No historical continuation requirement does not waive new-baseline Session Continuation, interrupted-execution recovery, or mutation idempotency.

## 5. Target responsibilities and dependencies

The following package layout is proposed to make ownership concrete.
Names may be adjusted for repository consistency, but the dependencies and responsibility boundaries are requirements.

| Package/area | Ownership |
| --- | --- |
| `internal/workflow/` | Existing legacy model, Definition, reducer, and domain validation |
| `internal/agentturn/` | Legacy preparation, application launch hooks, envelopes, publication prerequisites, business interpretation, and result consumers |
| New `internal/turnexecution/` | Durable technical lifecycle extracted from current mixed launcher/worker/recovery code |
| Existing `internal/runtime/agent/`, `agentevent/`, `execution/` | Reused neutral identities, connections, outcomes, event context, ledgers, resources, and capture references |
| `internal/runtime/session/` | Neutral durable Session coordination |
| `internal/runtime/pi/` | Checked runtime configuration, Pi connection, and protocol handling |
| `internal/runtime/execution/` and backend adapters | Existing process, state, resource, and backend mechanics |
| `internal/mcp/` | Generic transport, authentication, grant enforcement, admission/drain, and invocation lifecycle |
| `internal/mcp/github/`, proposed | Reusable GitHub capability providers: publication, open PR, native review, Issue/PR comments, PR/review/thread/CI reads, signing, provider evidence, publication read targets, and provider-specific mutation reconciliation |
| `internal/mcp/clarification/`, proposed | Reusable clarification group: `request_clarification`, `resolve_clarification`, `assess_human_input`, and `get_collaboration_record`, reaching GitHub comment publication through a bound channel port and persistence through bound ports |
| `internal/mcp/legacyworkflow/`, proposed | Tools and rules owned by the legacy Workflow: planning (`publish_plan_checkpoint`, `complete_planning`), confirm-prior-intent, report-blocked, Role-specific terminal-tool rules and schema overrides, and the bound PostgreSQL gateway adapters for legacy state |
| `internal/store/` | Existing legacy coordination and Workflow-keyed persistence, plus narrow platform persistence adapters and the result-publication/consumption transactions |
| `internal/collaboration/` | Integration-neutral clarification domain consumed by the reusable clarification group; its planning-checkpoint and implementation-authorization rules are consumed only by legacy-Workflow tools and the legacy coordinator |
| `reviewpolicy/`, `publication/` and related domain helpers | Existing domain validation and observations, consumed by legacy adapters rather than generic runtime |
| `internal/workspace/`, `stepbudget/`, `turnconfig/`, `retention/` | Existing resource, budget, configuration, and retention mechanisms, with application interpretation kept outside generic runtime |
| `internal/workflowaction/` | Legacy closure/action consumers, adapted to request technical stop/recovery and consume its results without making the platform select continuation |
| `cmd/omnigrex/` | Concrete composition and lifecycle |

Do not introduce a new common package for every existing type.
Extract only the projections required to remove concrete application and persistence dependencies.
Reuse existing lower-level execution and runtime-neutral event contracts where they already fit.
In particular, reuse or reshape `execution.Key`, `agentevent.Context`, execution ledgers/captures, `agent.Outcome`, `agent.SessionIdentity`, `agent.MCPEndpoint`, and `session.TurnPreparation` rather than shadowing them in a new `internal/turn/` hierarchy.
Keep existing correlation names opaque where a rename would only create churn.
Add a small shared leaf package only if an actual import cycle requires one.

The execution platform and generic MCP must not import the legacy coordinator, Workflow graph types, concrete PostgreSQL Store, or GitHub clients.
They can carry opaque correlation references without interpreting a Workflow.
The legacy coordinator may continue depending on its concrete PostgreSQL Store and Workflow domain.
It invokes the platform through neutral ports rather than driving Pi or backend process mechanics.
Concrete adapters are supplied by composition.
Concrete persistence adapters, GitHub capability providers, the clarification group, and legacy-Workflow tools may depend on both sides; do not include those adapters inside the generic core packages and then claim transitive independence.

Runtime instructions may contain application text supplied by the coordinator.
Neutrality means runtime does not parse or interpret Stage/Purpose/Definition objects, not that rendered text cannot mention a Stage.

## 6. Execution contract

### 6.1 Durable intent versus per-launch inputs

Keep durable intent separate from ephemeral materialized launch inputs.

Durable intent identifies:

- Stable request identity and canonical logical intent.
- Participant and Session references.
- Turn ownership and opaque correlation.
- Application prompt/input references and provenance.
- Required execution resources and capabilities.

Existing Stage, purpose, collaboration, and GitHub fields can remain in legacy application records.
They must not leak into the platform contract by aliasing `store.AgentTurnLease` or another large existing Store type.

The per-launch specification contains:

- Neutral execution identity, epoch, and control authority.
- Exact immutable Runtime Profile binding.
- Checked model/thinking and local-tool configuration.
- Rendered current instructions.
- Trusted workspace/resource requirements.
- Effective capability grant.
- Appropriate ephemeral runtime authentication.

It does not contain a Workflow Definition, StageDefinition, purpose enum, operator composer, raw application Profile, or a concrete Store lease.
Secrets are not part of durable intent hashing or replay equality.

The legacy materializer loads and validates application configuration.
The runtime adapter consumes checked values rather than rediscovering Profile policy.
Keep current repository Profile revision/provenance rules and immutable Participant runtime bindings.
The launch specification explicitly includes the preparation-resolved `stepbudget.Limit`; it is not recomputed from a new deployment default.

The following input-lifecycle matrix is normative for this refactor:

| Input | Captured or resolved | Launch/restart behavior |
| --- | --- | --- |
| Profile identity, exact repository revision, canonical Profile and permissions | Agent Turn preparation under current Profile-loading rules | Retain that Turn's provenance; validate against applicable current policy rather than silently selecting a different Profile |
| Participant Runtime Profile/image/platform/resource binding | Participant creation | Immutable; resolve and validate the same exact contract |
| Effective step budget | `PREPARE_AGENT_TURN`, resolving Profile `max_steps` against the then-current deployment fallback | Persist and enforce the resolved value; deployment B does not substitute its new fallback |
| Requested tool-path directories and environment mappings | Preparation snapshot | Retain requests but revalidate against deployment B's current allowlist before preparing paths |
| Code-owned guidance | Running binary | Compose from deployment B at each launch |
| Operator common/per-Role guidance | Loaded once per application startup | Compose from B's startup-loaded values; do not hot-reload the files per launch |
| Legacy Stage/Purpose compatibility | Legacy durable intent plus current legacy Definition | Revalidate through the application launch hook; incompatible intent fails closed |
| Role Policy and effective capability grant | Compile explicitly at launch/registration using current trusted policy and any explicit narrower request | Preserve today's default Role selection; freeze the registered set and never expand that set implicitly |
| Repository prerequisites and short-lived credentials | Relevant launch phases and capability invocation | Refresh as today; do not retain one launch token as finalization authority |
| Provider-auth entitlement | Validated model/auth selection and exact live Turn | Explicit neutral entitlement; recheck after credential refresh |
| Application prompt/collaboration context | Refresh after runtime readiness | Use the current fenced view and retain existing pending-input guards |

This preserves decisions 0002 and 0045 simultaneously.
The A/B test must distinguish fresh deployment guidance from frozen step-budget and Profile/configuration evidence.
An incompatible current allowlist, Role Policy, or Stage/Purpose must produce the existing fail-closed classification, not a silently repaired request.
Do not invent a preparation-time full capability-grant snapshot where current code has only a launch-time Role default.
The explicit-grant compiler replaces the ambiguous representation, not the current point at which the default Role tool set is selected.

### 6.2 Instruction and prompt timing

Preserve `docs/decisions/0002-use-current-deployment-agent-instructions.md`.
Code-owned guidance comes from the running binary.
Operator guidance is loaded once at startup.
Compose effective guidance for every Runtime Process launch, including retained Session continuation.
Do not compose it once when `PREPARE_AGENT_TURN` commits and persist it as the authoritative source for a later launch.

“Above the platform” describes ownership and dependencies, not an assumption that all inputs can be pushed before launch begins.
The platform calls two trusted, composition-injected application ports at defined lifecycle points.
Neither port receives a Workflow Definition through the platform API or a raw Store lease/OwnerToken.

**Port 1: `LaunchMaterializer.Materialize`.**
Call it for each launch at the current late session-configuration boundary, after workspace/process setup and before Pi initialization.
The legacy implementation resolves current guidance, validates captured inputs against current policy, and returns checked Session/runtime inputs.
Earlier repository/publication/credential prerequisites remain in trusted resource/application adapters used before dispatch; they do not schedule successors.
Do not move late validation earlier or later as an incidental optimization in this extraction.

**Port 2: `PromptPreparer.Refresh`.**
Call it after runtime readiness to obtain a fresh fenced application context and a bound prompt renderer.
Preserve the current ordering: refresh context, open mutation admission under current authority, then render the envelope and submit the prompt.
The bound renderer uses that refreshed context; it does not fetch another arbitrary context or submit a prompt itself.
Application data stays behind the port rather than becoming a generic platform prompt schema.

Both ports run under the original Turn deadline, which starts before launch.
They must not create a fresh Turn budget or hold a database transaction while performing external reads.
The platform checks authority before invoking them and before adopting their results or dispatching a prompt.
Application eligibility/revocation remains part of the PostgreSQL fence adapter, so closure or control transfer can still win the race.

Define neutral failure classes for denied/revoked authority, invalid captured configuration, unavailable prerequisites, dependency failure, deadline, and cancellation.
Retain diagnostic/subtype evidence so the legacy consumer applies today's prerequisite/infrastructure/blocked policies.
Do not map such failures to Workflow outcomes inside the platform.
A failed hook cannot open prompt admission or start a replacement Turn.
Cleanup still runs for any resources already created.
Invalid configuration currently classified as `ErrRuntimeBinding` must not become a transient retry solely because it crossed a port.

Audit copies or guidance fingerprints do not become replay authority.

### 6.3 Request and execution semantics

Submission must be durable and idempotent.
The same request identity and logical intent resolve to the existing request.
The same identity with conflicting intent is rejected.
An uncertain response does not authorize an independent prompt execution.

The platform owns execution mechanics, leases, Session attachment, global capacity, runtime lifecycle, capability lifecycle, captures, execution facts, and technical recovery.
It does not select a successor Stage or start another Turn because a business result was unsuccessful.
The Workflow coordinator owns autonomous-work budgets and the policy for requesting another Turn.

Keep the current timeout coverage, including launch work.
Keep fence validation before effectful dependency actions and around dispatch.
Heavy `engine.Create`, workspace preparation, capture transfer, external verification, and model prompts run outside database transactions.
Preserve the existing short `WithAgentTurnFence` transaction around `process.Start`; this is a deliberate exception, not evidence that all backend I/O belongs inside a transaction.
Preserve post-start validation and the single-connection-pool provisioning/capture regressions.

### 6.4 Result checkpoint and ownership

Introduce an immutable neutral execution-result checkpoint for one Turn/epoch when the platform has established the applicable technical completion and cleanup facts.
Its identity is the existing Turn/epoch key; do not introduce a separate ResultID.
It binds the source request and execution identity, ending/error facts, prompt evidence, closed mutation evidence, capture/stop references, origin authority, and canonical digest.
Reuse evidence by reference rather than duplicating the mutation ledger.
Keep original execution and recovery authority provenance, but never expose its secret tokens to a capability handler or result payload.

Checkpoint publication and insertion of a result-ready job are one transaction.
The notification destination is a trusted route registered by composition and bound to the request.
It is not a URL, agent argument, or repository-selected arbitrary job kind.
Unknown pending routes fail closed at startup; they are not silently discarded or mapped to the legacy handler.

A unique Turn/epoch key permits one final technical result.
Same-result replay returns the existing result and job; a different digest or route for that identity is rejected.
Progress and unresolved mutation state remain outside this immutable final checkpoint.
An unresolved drain or mutation barrier triggers technical recovery, not an apparently successful result.

The checkpoint is not a Workflow outcome and does not release the pending Session/owner coordination barrier.
Section 7 specifies the durable ownership transfer and consumption protocol.
Use forward-only migrations for the checkpoint, delivery state, and any required lifecycle constraints.
No new broker or generic event framework is needed.

### 6.5 Cancellation and recovery

Cancellation acceptance is not proof of completed cancellation.
Retain exact process-stop, capability-revocation, mutation-reconciliation, and Session-control barriers.

Startup recovery must not adopt an old prompt simply because a process still exists.
Expired or duplicate execution is fenced and reconciled under current rules.
Process absence, transport EOF, exit 137, uncertain creation, and an empty ledger are not interchangeable with positive stop or no-dispatch evidence.

There is not one universal eight-step cleanup path.
Characterize and preserve the following existing branches separately:

| Branch | Required behavior |
| --- | --- |
| Normal live finalization | Close durable admission, attempt gateway drain, inspect/classify residual mutations under valid authority, then cleanup and publish facts only when its required barriers hold |
| Unresolved drain | Stop can still be attempted; unresolved drain is not permission to remove evidence or treat mutations as settled |
| Launch failure | Clean whatever was actually created; do not assume normal prompt-ending or mutation-classification steps ran |
| Lost lease | Do not perform authoritative mutation classification or settlement using the stale lease; attempt only permitted cleanup and let fenced recovery establish facts |
| Restart/expired execution recovery | Use durable stop and mutation-reconciliation jobs; do not pretend a former process-local MCP registration can be drained after restart |

Within runtime cleanup, retain stop-before-capture, capture-or-positive-exemption-before-removal, and removal-before-scratch/workspace disposal.
A drain timeout must not authorize environment destruction.
The existing “calls finished but durable outcomes unresolved” classification can still permit stopped capture/removal where current barriers allow it, while mutation recovery remains pending.
Keep this distinct from a timeout with admitted work still running.
Ambiguous creation requires exact-key recovery; a missing process handle is not proof of no dispatch.

Keep OOM evidence, preparation-only cleanup receipts, capture admission/adoption fences, and independent cleanup deadlines.
The extraction is not permission to normalize these branches into a new ordering.
Do not override explicit cancellation or invalid protocol evidence merely because a tool invocation succeeded.

## 7. Transaction and persistence strategy

### 7.1 Chosen strategy

Use **atomic technical result publication followed by durable application consumption, with final legacy result acknowledgment and continuation remaining one PostgreSQL transaction**.
There is no reducer callback injected into the platform.
There is no rewrite of every legacy `BeginTx` operation into a new unit-of-work framework.

The boundary deliberately introduces a durable handoff, not an in-memory callback.
Technical execution can finish before business interpretation, but pending-result guards must prevent another writer or successor from bypassing interpretation.

### 7.2 Admission and authority

Keep the existing legacy preparation transaction: Participant/Session allocation, Profile/configuration evidence, CI/implementation admission, Turn identity, and execution command commit together.
Add the immutable registered result route to that admitted intent.
The platform claims execution through a neutral port implemented by the legacy PostgreSQL adapter.

The adapter still enforces the composite Workflow/Attempt/Participant/Session/slot eligibility checks currently used by acquisition and live fences.
Do not weaken `workflowAllowsTurns` into an early unchecked boolean.
The core platform sees valid or revoked authority, not Workflow statuses or a reducer.

### 7.3 Result publication and ownership transfer

When live technical completion is safe, one transaction:

1. Locks the exact execution authority and confirms applicable admission, stop, capture, and mutation barriers.
2. Inserts or verifies the immutable result checkpoint.
3. Inserts or verifies its registered result-ready job using a deterministic idempotency key derived from the Turn/epoch.
4. Transfers ownership out of the execution worker so its heartbeat can stop without causing an infrastructure retry.
5. Keeps the Turn pending application interpretation and preserves Session/Workflow exclusion.
6. Completes the execution job and revokes its dispatch/mutation authority.

Use the existing `SETTLING` state plus the checkpoint as the explicit normal pending-result representation.
Retain `active=true` and `completed_at=NULL` for the live pending Turn so existing Session/Workflow unique indexes and snapshot reconstruction still exclude another writer.
Clear the execution lease fields as a coherent group; the result job has its own delivery lease.
Expired-execution recovery must recognize a published pending result and recover delivery rather than infer an uncompleted prompt.
Release the execution slot in that publication transaction only after the required physical cleanup boundary is proven.
The pending business interpretation retains Session/Workflow exclusion, not a fictional live runtime-capacity lease.
Count the configured execution-capacity limit from real executing slots, not from pending application results.
Add explicit tests for this distinction and ensure it cannot permit extra live Runtime Processes or leave an expired slot as the only cleanup mechanism.

For already-fenced recovery, the Turn can remain inactive with its recovery barrier pending, as it does today.
The acknowledgment of the last stop/reconciliation barrier publishes the result and result-ready job instead of reducing or scheduling successors.
Keep recovery provenance and exclusion until the application consumes or transfers the result.
Do not reconstruct a live execution lease to run application settlement.
If live checkpoint publication races expired-execution recovery, the shared source-row lock and authority check choose one publisher.
Recovery finding an existing checkpoint verifies its binding and ensures delivery rather than replacing it with a differently classified result.

### 7.4 Application consumption

Composition registers a legacy result-consumer job kind and worker.
It claims delivery under its own job lease, validates the immutable result binding, and obtains fresh business evidence outside long-held transactions.
It then invokes a narrow legacy consumption transaction using result-job authority and the original source provenance, not a fabricated old execution lease.
Adapt `OutcomeReconciler` and its data readers to obtain source context through result/verification-job authority.
They must not call a live-lease-only execution-context API after ownership transfer or temporarily restore the old owner token.
Original execution context, closed ledger, and capture references are read-only source evidence; fresh external observations use current operation-scoped credentials.

That transaction:

- Locks current Workflow, Attempt, Session/control state, source Turn, result, and delivery ownership.
- Checks whether the same result has already been applied.
- Revalidates current revision, resource identity, pending human input, closure, and authorization conditions.
- Applies existing outcome interpretation, reducer/action behavior, and budgets.
- Persists Workflow changes, effect/successor jobs, and a unique result-consumption receipt.
- Finalizes applicable Turn/recovery state and releases its pending barriers.
- Acknowledges result delivery atomically with those changes.

Existing coarse legacy settlement helpers may be factored and reused inside this transaction.
Do not require all legacy policy to leave SQL, and do not duplicate that policy in a memory Store.
This is the narrowly scoped platform-to-application seam required by Option B.

If evidence remains temporarily unavailable, the consumption transaction hands the result to the existing bounded corroboration/revalidation mechanism.
Inserting the corroboration record, keyed by the same Turn/epoch, is the legacy consumer's receipt and acknowledges delivery in the same transaction.
Optionally add a foreign key from the corroboration Turn/epoch to the checkpoint; do not add a second result identity or a separate "transferred but not consumed" receipt state.
Business finalization then stays with corroboration as it is today, and its existing pending-Workflow uniqueness keeps the Workflow excluded.
Only one verifier/consumer owns progress for that result at a time.
Do not create a second deadline, prompt, or mutation to verify a completed Turn.

Corroboration currently anchors its authority on the original execution owner token hash.
Re-anchor it to result-job or verification-job authority, because this section forbids reconstructing the old execution lease after ownership transfer.

Closure can retire a pending result using its recorded technical proofs and a cancelled/superseded receipt; it must not reactivate the Turn or treat missing resources as new stop evidence.
Pending results and their active verification transfers protect required captures, source evidence, and retained state from collection until finalization or explicit safe retirement.

### 7.5 Crash, failure, and replay contract

| Failure point | Required result |
| --- | --- |
| Before publication transaction commits | No partial checkpoint/job transfer; execution or technical recovery retains authority |
| Publication commit acknowledgment is lost | Replay verifies the same checkpoint and ready job; no second prompt |
| Worker dies after publication | Durable ready job is discoverable without a live launcher or callback |
| Consumer dies while reading external evidence | Delivery lease can be reclaimed; no business receipt or successor exists |
| Application transaction rolls back | Result remains pending; no budget charge, successor, or partial finalization |
| Application commit acknowledgment is lost | Result receipt and deterministic action identities prevent duplicate application |
| Corroboration hand-off or verifier dies | Existing durable verification ownership resumes for the same Turn/epoch with its original deadline |
| Closure/control transfer races consumption | Locked current state determines the result; stale evidence cannot revive stopped work |
| Delivery attempts are exhausted | Preserve the checkpoint/barriers and surface failure through legacy escalation/operational diagnostics; never silently mark the result consumed |

Delivery retries are not autonomous-work retries and must not replenish or consume Workflow budgets.
Startup must validate registered routes and leave pending work recoverable.
Technical stop/reconciliation acknowledgments no longer choose business continuation.

### 7.6 Explicit schema debt and constraints

**The production platform persistence remains Workflow-keyed in phase one.**
`agent_turns`, Sessions, Participants, jobs, their foreign keys, and Workflow-wide uniqueness still encode the legacy owner model.
Calling those constraints adapter policy does not relocate them out of shared tables.
Retain them explicitly as phase-two schema debt.
The production PostgreSQL adapter is not yet a provider-neutral owner implementation.

Keep current SQL purpose/outcome enumerations and bounded-policy checks, including CI repair and infrastructure limits, as legacy defense in depth.
Do not remove or generalize them solely to make the new core look neutral.
They are tested through legacy PostgreSQL integration tests, not copied into a fictitious generic memory coordinator.
Phase two must deliberately replace incompatible policy-shaped schema constraints.

Conformance for extracted platform/gateway ports still covers observable leases, epochs, CAS transitions, operation identity, admission closure, pending-result exclusion, and replay.
The memory adapter models those neutral contracts; it does not reproduce every legacy SQL CHECK or planning rule.
PostgreSQL-only owner integration tests cover the remaining Workflow hierarchy and fixed legacy policy.

`Store` may retain a reducer and `role.PolicyCatalog` for its legacy application methods.
Neutral platform/gateway ports must not require either concrete type, and their technical lifecycle methods must not invoke the reducer.
Read-only legacy telemetry descriptors and presentation policy can remain inside the legacy boundary.

A later provider-neutral database or remote coordinator is not a drop-in change.
Phase two must address owner identity, admission, result consumption, and any distributed-delivery integration explicitly.

## 8. Capability and credential boundary

The generic gateway owns transport, authentication, immutable grant enforcement, per-Session mutation serialization, durable reservation, invocation lifecycle, admission/drain, and result recording.
Capability adapters own tool meanings, resource-specific eligibility, signing, publication state, CI provenance, and provider-specific reconciliation.

Group the non-generic tools by who will reuse them:

- **GitHub capability providers** implement provider operations that a configurable coordinator's Stages also need: publishing changes, opening PRs, native review, Issue/PR comments, and PR, review, thread, and CI reads.
- **Reusable clarification group** implements Work Item clarification that a configurable coordinator's Stages also need: `request_clarification`, `resolve_clarification`, `assess_human_input`, and `get_collaboration_record`, over the `internal/collaboration` domain.
- **Legacy-Workflow tools** implement behavior that belongs to today's Workflow: planning (`publish_plan_checkpoint`, `complete_planning`), confirm-prior-intent, report-blocked, Role-specific terminal-tool rules, and Planner schema overrides.

Make this grouping while moving each tool into the hook contract, so phase two does not move the same code again.
GitHub providers and the clarification group must not import legacy-Workflow tools.
The clarification group must not import the GitHub providers either; it reaches GitHub comment publication through a bound channel port supplied by composition.
GitHub providers may still depend on legacy publication, Change Proposal, and read-target state in phase one through bound ports; record that dependency as phase-two debt rather than claiming the providers are already neutral.
The clarification group may likewise still depend on Workflow-keyed collaboration persistence and the legacy pending-human-input guards through bound ports; record that dependency as phase-two debt too.
Where one current tool mixes provider or clarification behavior with legacy-Workflow rules, keep that operation in its reusable group and supply the legacy rule as a separately bound check.

The split must include less obvious application logic currently inside the gateway:

- Tool-specific scope checks.
- Mutation reservation metadata.
- Publication signing and identity.
- Publication-derived read targets.
- Snapshot-installation and publication-tip branches.
- Store-specific business rejection interpretation.
- Durable retrieval coverage used by collaboration fences.
- `validateTokenScope` and `backendScope` parsing the raw application Profile.
- Planner-specific schema overrides and Stage-specific telemetry.
- Legacy unsigned-reservation signature normalization.

Keep all current tool names and external request/response semantics in phase one.
The goal is ownership separation, not a new tool protocol.
Static Go composition is sufficient; do not build dynamic plugin discovery.

### 8.1 Neutral persistence and per-tool hooks

Replace the gateway's Store-shaped port with a registration-bound neutral ledger.
Its operations validate live authority, reserve a canonical mutation, start/complete/fail/mark unknown, acknowledge replay, and durably record read evidence.
Reservations expose neutral identity/state/provenance and result bytes, not `store.MutationReservation` or a raw lease.
The PostgreSQL binding translates to existing Store operations while enforcing current composite fences and business admission guards.
The memory binding implements the same extracted contract without a Workflow graph.
The gateway must not import either binding.

Bind sensitive authority into the ledger or narrowly scoped closures at registration.
Do not export a lease, OwnerToken, or unrestricted Store to the tool backend merely because unexported `Invocation` fields otherwise prevent a package move.
Publication recording and snapshot installation use operation-specific bound ports, not a general “run with lease” escape hatch.

The static tool binding must cover these phases:

| Phase | Adapter responsibility and required ordering |
| --- | --- |
| Catalog/schema | Supply the approved definition, including legacy Role-specific schema changes, without mutating a shared catalog |
| Scope authorization | Validate provider/resource/revision relationships against the bound trusted scope |
| Argument normalization/signing | Replace untrusted signing input and canonicalize arguments before reservation; persist and execute the same canonical request |
| Mutation planning | Supply external resource metadata and any legacy admission evidence through bound ports |
| Execution | Receive a credential-free invocation and only the specific scoped operations it requires |
| Replay validation/restoration | Verify original operation identity and restore permitted read/publication state without repeating the effect |
| Read evidence | Record success durably before returning where collaboration coverage depends on it |
| Rejection mapping | Translate explicit business rejection into safe messages while preserving definite non-admission versus ambiguous persistence failure |

This is a fixed Go hook contract for the current tool implementations and test capability, not a programmable policy framework.
The gateway still enforces the generic grant, per-Session serialization, reservation order, deadlines, and durable operation state machine.
Only the persistence binding may establish definite non-admission from the transaction outcome; an arbitrary dependency error or absent row is not proof.

Durable retrieval-coverage policy and hardcoded legacy terminal-tool checks may remain in legacy Store methods under Option B.
Move access to terminal-tool checks behind the bound legacy-Workflow adapter, and access to retrieval coverage behind bound ports supplied to the clarification group and the legacy-Workflow adapter, rather than claiming the generic gateway or GitHub providers implement that policy.
Their continued SQL location is documented debt, not a reason to weaken the guard.

### 8.2 Grant and resource rules

Current Role Policy is the upper bound at materialization, registration, invocation, and new mutation admission.
Preserve the explicitly limited retired-Role recovery exception described below.
An execution-ready request is not permission to trust arbitrary caller-supplied tool lists.
Fix grant ambiguity before integrating a new grant compiler.
Today `len(AllowedTools)==0` expands both nil and empty lists into the full Role grant.
The new generic registration takes an explicit compiled tool set; zero tools must never expand to full authority.
The legacy compiler explicitly supplies its current Role tool set rather than relying on an empty-list fallback.
If a runtime configuration cannot support a zero-tool execution, it may reject it closed; it must not grant more tools.
Test zero, omitted/default compilation, duplicates, unknown tools, and Role-exceeding grants before routing production calls through this contract.
The legacy grant compiler supplies the same effective Role capabilities as today.

Use provider-neutral resource references with namespace, kind, canonical identity, parent relationship, and exact revision where applicable.
The concrete adapter still validates all GitHub relationships and authority.
Do not turn an absent Pull Request into access to any Pull Request.
Do not replace a pinned starting head with a mutable branch tip.
Do not accept arbitrary URLs or caller-selected credential identities as validated scope.

Successful same-Turn publication may advance the read target under the existing evidence chain.
It must not rebind mutation authority.
Preserve that distinction from `internal/mcp/read_target.go`.

### 8.3 Credential handling and recovery exception

Preserve repeated acquisition of short-lived repository credentials at the existing meaningful boundaries.
Do not capture one token into durable intent and assume it remains valid through slow launch and execution.
Do not place GitHub credentials in the agent guest, backend labels, persisted prompts, or logs.
Keep credential authority selected by operation, including independent Reviewer authority for native review.
Retain redaction for every acquired credential generation.

Runtime provider authentication also needs an explicit validated entitlement bound to live Turn authority.
The current `/runtime/provider-auth` behavior must not continue depending on a raw stored application Profile inside generic gateway code.
Preserve the authority recheck after credential refresh.

Retain `retiredRoleRecoveryAuthority` as a named exception for reconciling already-admitted fenced operations when the original Role no longer exists in the current catalog.
Its fixed operation-to-credential authority and exact ledger/resource provenance remain required.
It does not authorize a new prompt, grant, or fresh business mutation.
Do not broaden it to bypass a tool denial on a Role that still exists; retain the current distinction.
Waiving pre-cutover continuation does not justify deleting this new-baseline recovery behavior.
Remove unsigned-reservation compatibility only after verifying that all newly admitted reservations have the required current-format canonical signing evidence.

Local permission neutralization must not claim stronger isolation than exists today.
For example, denying Reviewer `edit` and `write` is not a complete filesystem sandbox while `bash` remains available.

## 9. Legacy decision inventory and phase-one treatment

This is an inventory for routing and safety review, not a requirement to rewrite every listed path.
Direct scheduling, outcome rewriting, raw SQL policy, and presentation decisions count even when no `.reducer` call appears.

| Path | Important current locations | Option B treatment |
| --- | --- | --- |
| Event-to-trigger policy | `internal/github/webhook/processor.go:378-420` | Retain legacy label/PlanningOnly mapping in webhook intake; tests drive it through public GitHub events |
| Event application | `internal/store/workflow.go` | Retain legacy PostgreSQL reduction and admission |
| Deferred-event replay and successor reselection | `internal/store/workflow_acknowledgements.go:108-332` | Retain policy; verify it still sees pending result/closure barriers |
| Configuration conflict/preparation failure | `internal/store/preparation.go` | Retain business decisions; expose only checked technical requests |
| CI routing and repair-budget reset | `internal/store/review_admission.go:319-449` | Retain SQL/Go policy and admission atomicity |
| Live settlement | `internal/store/settlement.go:117-303` | Adapt to result-consumer authority and atomic receipt/finalization |
| Recovery stop acknowledgment and settlement | `internal/store/turns.go:838-875`, `internal/store/settlement.go:308-606` | Replace lifecycle-triggered reduction with atomic checkpoint/notification; retain business mapping in the legacy result consumer |
| Terminal corroboration | `internal/store/terminal_corroboration*.go` | Keep Turn/epoch identity and deadline; re-anchor authority from the old execution owner to result/verification-job authority |
| Revalidation and direct redirect scheduling | `internal/store/terminal_revalidation.go:306-430` | Retain application continuation; make result completion/transfer coherent |
| Mutation-recovery exhaustion | `internal/store/mutation_recovery.go` | Technical workers publish facts/failures; legacy handlers retain Human Handoff policy |
| Human-input continuation | `internal/store/collaboration.go:244-266` | Retain direct legacy scheduling; pending-result exclusion must hold |
| Outcome rewriting to clarification wait | `internal/store/collaboration.go:405-440` | Retain and test at result-consumption commit |
| Implementation withdrawal | `internal/store/collaboration.go:217-228` | Retain reduction and preparation cancellation |
| Planning reopening/admission | `internal/store/implementation.go` | Retain policy and exact-authorization fences |
| Closure settlement | `internal/store/workflow_acknowledgements.go:1107`, `internal/workflowaction/closure_workers.go` | Adapt technical requests/results; keep reduction in the legacy closure consumer |
| Retention completion | `internal/store/retention.go:465-522` | Retain legacy lifecycle/policy and protect pending result evidence |
| Action exhaustion | `internal/store/workflow_action_failures.go:265-294` | Retain escalation and barrier policy; integrate result-delivery failure |
| Terminal Role/tool and publication rules | `internal/store/terminal_corroboration_checkpoint.go:56-77`, `publication_association.go:41` | Retain in the legacy-Workflow tool group and legacy result consumer, not in GitHub providers |
| Label/waiting presentation | `internal/store/workflow_github_effects.go`, `human_input_presentation.go` | Retain decision-0069 behavior; generic core must not interpret label states |
| Observability descriptors | `internal/store/observations.go`, acknowledgement paths | Retain legacy descriptors; do not leak Stage types into generic events |

Line references describe the exploration baseline and should be rechecked after edits.
Inventory direct uses of `role.PolicyCatalog` as well as reducer calls; `Store` uses policy during recovery, acknowledgments, and actor binding, not only initialization.
Do not move these checks into a generic component accidentally.

Keep fixed SQL limits, Turn-purpose/settlement enums, and legacy tool-name guards as explicit legacy schema policy in phase one.
Phase two owns their deliberate generalization.
The generic memory adapter is not expected to duplicate all these legacy rules.

## 10. Implementation work packages and delivery

The work packages below describe the content of the extraction.
The delivery slices at the end of this section define the order in which that content is implemented and merged; each slice names the work packages it covers.
Implement in coherent slices with tests, not one large package shuffle.
Temporary refactoring adapters may support incremental work, but the final implementation must not retain duplicate old/new writers or compatibility-only fallback paths.

The work-package numbering below replaces the broader previous revision.
Merge small gated slices to main rather than keeping a long-lived rewrite branch.
Each decision path keeps one authoritative writer; do not run old direct settlement and new result consumption for the same Turn.

### WP1: boundary scenarios and contract inventory

Confirm that the existing PostgreSQL integration suites cover the legacy behaviors listed in section 11.1, and add a focused test only where a listed behavior has no current coverage.
Add the boundary scenarios listed in section 11.1 for the seams this extraction changes.
Write them with existing integration fixtures; they do not need to be portable to another coordinator.

Complete the scope/authority inventory in sections 6 through 9 and write result-protocol failure tests.
Identify which existing runtime types can be reused before adding shared types.

Exit: current behavior is protected by existing suites plus boundary scenarios, and the inventory is reviewable.

### WP2: neutral Session/Pi boundary

Move graph/Profile interpretation into the legacy launch materializer and make Pi consume checked neutral inputs.
Reverse the current dependency where Pi constructs the durable Session coordinator.
The execution owner supplies `runtime/session` coordination around a Pi `agent.Connection`.
Reshape existing Session preparation/authority contracts instead of adding a parallel identity hierarchy.

Include automation prompts and the `HumanPromptLease` path: admission, heartbeat, exact reopening, replay, uncertain expiry, and release.
Update model/thinking validation, diagnostics, doctor/preflight, and fixture composition.
Preserve Session IDs, capability comparison, startup deadlines, and retained-state format.

Exit: Session/Pi core no longer imports Store, legacy Profile/instruction composition, or Workflow graph types.

### WP3: fail-closed grants and generic gateway

Land the explicit-grant semantics and regression tests before the new compiler.
Then split generic MCP from capability adapters using the neutral ledger and per-tool hooks in section 8, placing each tool in the GitHub provider, reusable clarification, or legacy-Workflow group as it moves.
Include raw Profile parsing, Planner schema overrides, signing-before-reservation, retrieval coverage, publication reads, invocation rejection, provider-auth entitlement, and bound authority access.
Do not simply export the old private lease fields.

Run the real generic gateway with a trivial non-GitHub capability, including a mutation, against both extracted ledger implementations.
WP2 and WP3 may proceed independently after the minimal shared contracts are settled.

Exit: the generic gateway has no Store/GitHub/legacy imports and does not expand an empty grant; GitHub providers and the clarification group do not import legacy-Workflow tools, and the clarification group does not import GitHub providers.

### WP4: durable result protocol in vertical slices

Introduce checkpoint/notification storage and the narrowly scoped consumption transaction before extracting the full platform service.
Adapt the current worker and legacy Store methods incrementally; do not introduce a general legacy unit of work.

Deliver gated steps in this dependency order; delivery slices S6, S7, and S8 implement them:

1. Checkpoint, registered route, result-ready job, pending-result ownership, consumer authority, receipt, and normal live settlement together.
2. Expired/live recovery stop and mutation acknowledgments, eliminating lifecycle-triggered reduction.
3. Corroboration and revalidation hand-off keyed by Turn/epoch, re-anchoring their authority away from the old execution owner token and preserving original deadlines, evidence, and one consumer owner.
4. Closure, cancellation, action exhaustion, and retention interactions with pending results.

For each slice, test crash/replay and update the real PostgreSQL adapter before moving the next path.
Legacy CI, collaboration, and presentation policy remain where they are, but their interaction with the new pending-result state is tested.

Exit: live and recovered technical completion always reach application policy through durable delivery; no result is lost when the producing worker exits.

### WP5: extract the technical execution platform

Extract lifecycle code from `internal/agentturn/runtime.go`, `execution_worker.go`, `stop_worker.go`, and relevant startup mechanics into `internal/turnexecution/`.
Wire the named launch/prompt hooks, checked input matrix, neutral capability lifecycle, and result publication.
Leave application preparation, business verification, legacy retry decisions, and result consumers in the legacy adapter.
Use narrow PostgreSQL-bound authority/resource operations rather than importing concrete Store into the core.

Preserve branch-specific cleanup, creation/start fence distinction, capture ownership, credential reacquisition, timeout coverage, and technical recovery.
Do not rename existing backend or Session types solely to relocate them.

Exit: a non-legacy test coordinator runs the real platform and real generic gateway with no Workflow Definition or GitHub identity, using neutral memory ports.

### WP6: production wiring, debt audit, and qualification

Compose the platform, Session coordinator, generic gateway, legacy tool bindings, launch hooks, result consumers, and persistence adapters explicitly.
Retain legacy serial behavior and all remaining PostgreSQL-backed policy.
Audit every lifecycle acknowledgment for direct reducer calls or successor scheduling that should have moved to the application consumer.
Do not expand this audit into extracting all legacy SQL policy.

Add dependency checks, repository conformance tests, ADR/documentation changes, explicit phase-two debt, manual cutover prerequisites, and final backend qualification.

Exit: production uses the new boundary, known schema/legacy debt is accurately described, and all applicable gates pass.

### Delivery slices

Each slice merges to main as one PR.
Tracks run in parallel worktrees.
In the test-first column, "red" means the slice starts with failing tests, and "guard" means existing suites are the behavior baseline.

| Slice | Goal | Plan coverage | Depends on | Test-first | Size |
| --- | --- | --- | --- | --- | --- |
| S1 Safety net and inventory | Map every section 11.1 behavior to an existing or new gap test; inventory reducer and `role.PolicyCatalog` uses; agree minimal shared contracts | WP1 (minus new-seam scenarios) | none | guard (characterization) | S-M |
| S1b Closure during pending recovery | Pre-existing defect found by S1 (inventory section 2.1): closure waits for expired-execution recovery barriers, recovery acknowledged during or after closure retires without business reduction, collection waits for recovery, and recovery workers never crash the process on this path | WP4.4 behavior applied to the legacy recovery path | S1 | red (closure and recovery acknowledgment scenarios, both CLOSING and already-CLOSED orders) | M |
| S2 Fail-closed grants | Zero or empty tool sets never expand to full authority; the legacy compiler supplies the Role set explicitly | WP3 first step, 8.2 | none | red (empty-grant tests) | S |
| S3 Session without Store | `runtime/session` uses neutral authority ports; the execution owner, not Pi, constructs it; includes `HumanPromptLease` | WP2 first half | S1 contracts | red (dependency test) | M |
| S4 Pi checked inputs | Legacy launch materializer and prompt preparer; Pi stops interpreting Stage, Purpose, and Profile; doctor, preflight, and fixtures; deployment A/B test | WP2 rest, 6.1-6.2, 11.2 | S3 | red (dependency test); the A/B test is a guard | M-L |
| S5 Generic gateway core | Neutral ledger, hook contract, provider-auth entitlement, `TokenScope` without the raw Profile; reusable clarification group and `legacyworkflow` group moved; trivial mutating capability on memory and PostgreSQL ledgers | WP3, 8.1 | S2, S1 contracts | red (ledger conformance, trivial capability) | L |
| S6 Live result protocol | Checkpoint, result-ready job, pending ownership, consumer authority, live corroboration re-anchoring, closure and retention of live pending results, route validation, delivery exhaustion; the old live `SettleAgentTurn` call removed in the same PR; the ADR superseding the ADR 0007 clause lands here | WP4.1, parts of WP4.3 and WP4.4 | S1, S1b | red (boundary scenarios: delivery, crash/replay, rollback, duplicate, exhaustion, closure race, corroboration receipt, capacity) | L |
| S7 Recovery publication | Stop and mutation-reconciliation acknowledgments publish instead of reducing; recovered corroboration and revalidation hand-off; retired-Role exception kept | WP4.2, rest of WP4.3 | S6 | red (recovery scenarios) | M-L |
| S7a GitHub capability providers | Publication and signing before reservation, read targets, snapshot and tip installation, CI reads, native review, and rejection mapping moved into `internal/mcp/github`; the temporary old tool path deleted | WP3 rest | S5 | red (dependency tests) | M-L |
| S8 Remaining pending-result interactions | Closure retiring recovery-pending results; action-exhaustion integration of delivery failure (folded into S7 if small) | WP4.4 rest | S7 | red (closure and cancellation scenarios) | M |
| S9 Extract `internal/turnexecution` | Lifecycle code moved behind PostgreSQL-bound authority and resource ports; all cleanup branches preserved | WP5 | S4, S7, S7a | red (dependency test); the move is guarded by existing suites | L |
| S10 Non-legacy coordinator and platform conformance | A test coordinator drives the real platform and real gateway without a Definition or GitHub identity; platform conformance on memory and PostgreSQL | WP5 exit, 11.2, 11.3 | S9 | red (written against the intended API before S9 finishes) | M |
| S11 Debt audit, docs, qualification | Lifecycle acknowledgment audit, architecture docs, terminology, cutover procedure, phase-two debt list, full gates including Microsandbox on the KVM qualification host | WP6 | S10 | none | S |

Tracks:

- Track A: S2, S5, S7a.
- Track B: S3, S4.
- Track C: S1, S1b, S6, S7, S8.
- Then S9, S10, and S11 in order.

Notes:

- Merge S2 early; expect conflicts in `internal/agentturn/runtime.go` and `cmd/omnigrex/main.go`.
- Composition is wired in each slice, so S11 is audit and documentation, not a wiring PR.
- S6, S7, and S8 change execution-state semantics.
  Each is releasable only with the manual quiescence cutover in section 12; deploy them as one batch so operators quiesce once.
- The reusable clarification group reaches GitHub comment publication through a bound channel port, not by importing the GitHub provider.
- Phase one has no separate high-level ATDD step.
  `mise run test-integration`, `test-pi-workflow`, `test-pi-recovery`, `test-pi-deployment`, and the store integration suites are the behavior acceptance tests and must stay green and unchanged.
  The red tests listed above are written first by the test subagent.
- Phase one is qualified, not released, before phase two starts: all phase-one gates in section 11.6 must pass on main, including the Microsandbox gates on the KVM qualification host.

### Delivery process

Every slice follows these steps; the phase-two plan uses the same process.

1. **Worktree and branch.**
   Each slice gets its own git worktree and branch, cut from main.
2. **ATDD step, only where the slice table says so.**
   A test subagent writes high-level acceptance tests from the plan, not from code: events in, observable effects out, through the slice's named test harness.
   It runs them and confirms they fail for the expected reason (missing behavior, not compilation noise or broken fixtures), and records the failing output.
   The tests land as their own commit on the slice branch, which is the reference point for the integrity review.
   Red tests never merge skipped.
   For slices without an ATDD step, the existing suites named in the slice are the behavior baseline and must pass before and after.
3. **Implementation step.**
   An implementation subagent implements the slice until the acceptance tests and all gates pass: `mise run check`, the slice's narrow tests, and `mise run test-integration` or the Pi and Microsandbox gates where the slice says so.
   It must not edit the ATDD tests; if it believes a test is wrong, it stops and reports the reason instead of changing it.
4. **Review step: two independent subagents in parallel.**
   - **Integrity review:** looks for test gaming, test tampering (the diff of test files since the ATDD commit), weakened assertions, skipped or deleted tests, special-casing of test inputs, overfitting to fixtures, mocks replacing the code under test, and disabled or bypassed gates.
   - **Correctness review:** reasons from the plan and decisions, not from the tests: does the change implement the specified behavior, preserve safety invariants (fences, authority, idempotency, atomicity, actor policy), and avoid scope creep or compatibility-only code?

   Each review reports findings with severity (important or nit) and a concrete failure scenario.
5. **Fix loop.**
   Any important finding goes back to the implementation subagent in the same slice and worktree.
   After fixes, both reviews run again on the full slice diff.
   The loop repeats until neither review has important findings; nits are listed in the PR.
   If important findings remain after three fix rounds, work stops and Mariusz decides.
6. **PR and merge.**
   Commits carry no agent co-author lines.
   The PR targets main and states the slice goal, acceptance evidence, and review summary.
   After CI passes, the PR is squash-merged, and the slice branch and worktree are deleted.
   Nothing is force-pushed; conflicts are resolved by merging main into the slice branch.
7. **Gate between slices.**
   The next dependent slice starts from the merged main branch, never from an unmerged slice branch.

Work stops for Mariusz's decision when a settled decision or an accepted ADR proves infeasible, or when a slice cannot pass without weakening a test, a gate, or a safety invariant.

## 11. Verification design

### 11.1 Legacy behavior coverage and boundary scenarios

Run the real legacy coordinator and its PostgreSQL-backed policy through the existing integration suites, including `internal/store/*_integration_test.go`, the phase9 restart/retention matrix, and the Pi Workflow gates.
These suites must keep covering the following legacy behaviors; add a focused test only where a behavior has no current coverage:

- Direct activation through accepted review.
- Changes requested and Developer continuation.
- Stale review without consuming the accepted-review budget.
- CI wait with no Reviewer allocation, failure repair, successful reset, and exhaustion.
- Planning confirmation versus exact implementation authorization.
- Late human input, withdrawal, and planning reopening.
- Clarification and continuation in the retained Session.
- Cancellation/closure while execution or mutation recovery is pending.
- Duplicate event/result delivery and failed external actions.

Add boundary scenarios for the seams this extraction changes: live result delivery, live and expired recovery publication (including stop and mutation-reconciliation acknowledgments), closure or cancellation with a pending result, duplicate delivery, and delivery exhaustion.
They may use existing integration fixtures and assert PostgreSQL state where that is the contract under test.
They are not required to be portable to another coordinator.

A portable events-in/effects-out driver is deferred to the start of phase two.
Build it then against the still-running legacy coordinator, scoped to the behaviors phase two deliberately preserves.
An intentional later product change requires an explicit changed expectation, not pretending the extraction already changed the policy.
Building a complete memory implementation of the legacy coordinator is explicitly out of phase-one scope.

### 11.2 Platform contract tests

A small non-legacy coordinator must drive the real platform, real Session coordination, and real generic gateway.
Use a trivial test capability with at least one mutation so that grant enforcement, reservation, replay, draining, and per-Session serialization are exercised rather than mocked away.
Runtime processes/resources and external business effects may be controlled test implementations.
The memory fixture must not construct a legacy Definition, raw application Profile, or dummy GitHub identity.
It proves core/contract neutrality, not a generic production PostgreSQL owner schema.

Cover idempotent acceptance, conflicting intent, Session serialization, global capacity, cancellation races, lease loss, instruction freshness, mutation drain, result recovery, and no duplicate prompt after lost acknowledgment.
Add extraction-level freshness coverage; the current render-level test does not prove this path.
In this memory fixture, freshness means the platform invokes the launch materializer and prompt preparer on every launch, including retained-Session continuation, and never caches or replays their earlier results.
It uses the test coordinator's own materializer, so it cannot prove legacy guidance composition.

Prove the deployment A/B contract separately with the real legacy materializer in a PostgreSQL integration test, because it depends on legacy guidance, Profile provenance, and step-budget resolution.
Prepare under deployment A and launch under B with the same retained Session and Profile provenance.
Verify B's code-owned and operator guidance but A's captured effective step budget, plus B's current allowlist/policy validation.
Also test that a B policy/allowlist rejection fails closed rather than recomputing the durable request.
This test satisfies the decision 0002 requirement that a retained Agent Session receives new deployment instructions on its next launch.

### 11.3 Repository conformance and PostgreSQL integration

Create one reusable conformance suite for each extracted platform/gateway repository contract and run it against memory and PostgreSQL bindings.
Cover observable rollback, exact lease/epoch/control authority, conditional writes, single-writer exclusion, reservation identity, replay conflicts, admission closure, result publication, route binding, delivery ownership, and consumption acknowledgment.
The PostgreSQL fixture may provision real legacy owner records outside the core contract.
Do not use missing legacy CHECK constraints in the generic memory adapter as evidence that the production database is neutral.

Conformance establishes matching port behavior, not identical SQL isolation or reproduction of every legacy domain rule.
Retain dedicated PostgreSQL races and constraints tests for fixed budgets, purpose/outcome enums, hierarchy eligibility, and runtime uses of `role.PolicyCatalog`.
Do not copy the full legacy schema's coordination policy into memory.

Inject failures before and after admission, checkpoint-plus-notification commit, ownership transfer, business verification, and final consumption commit.
Test lost commit acknowledgments and duplicate consumers.
Verify rollback, replay identity, no duplicate successor, no duplicate budget charge, no premature readiness, and no unsafe authority release.

Retain races involving closure, withdrawal, human control, admission, and recovery.
Keep the single-connection-pool provisioning/capture regression.
Memory tests do not establish database isolation or durability.

### 11.4 Security and recovery regressions

Retain and extend existing coverage around:

- Fence-first launch and exact epoch/control revision.
- Timeout including launch.
- Overlapping registrations serialized per Session.
- Admitted mutations surviving HTTP cancellation.
- Explicit empty grants and Role Policy subset enforcement.
- Provider/parent/revision mismatch and forged scope.
- Operation-selected credentials and safe authority formatting.
- Runtime-auth access requiring a live entitled Turn.
- Definite non-admission versus ambiguous commit.
- Read-coverage barriers.
- Publication-read advancement without mutation-scope rebinding.
- Confirmed stop, terminal capture, positive exemptions, and exact cleanup.
- Mutation reconciliation and terminal corroboration without another prompt or mutation.

Useful current suites include `internal/agentturn/*_test.go`, `internal/mcp/*_test.go`, `internal/runtime/session/*_test.go`, and `internal/store/*_integration_test.go`.
Specific anchors include `execution_launcher_integration_test.go`, `recovery_settlement_integration_test.go`, `settlement_integration_test.go`, `implementation_integration_test.go`, and `phase9_restart_retention_matrix_integration_test.go`.

### 11.5 Dependency tests

Extend `internal/runtime/execution/dependencies_test.go`.
Use import-graph checks, such as `go list -deps` with the applicable build contexts, to enforce that the generic platform, Session, Pi, and generic `internal/mcp` packages cannot reach Workflow, `internal/github`, concrete Store, or application Profile/instruction composition.
An alias to a forbidden Store type still requires a forbidden dependency.
Do not promise exported-type proof from the current syntax-only parser or add `golang.org/x/tools` solely for that claim.
Review the actual public contracts for accidental authority exposure and untyped application option bags.
Classify fixture-only composition explicitly, including `agent/pi/fixture/main.go`, rather than ignoring all fixtures or banning legitimate composition roots.
The generic MCP parent must not import its GitHub provider, clarification, or legacy-Workflow children.
GitHub providers and the clarification group must not import legacy-Workflow tools, and the clarification group must not import GitHub providers.
Concrete adapters are checked as adapters, not incorrectly held to the generic-core dependency rule.

### 11.6 Commands and backend evidence

During implementation, run narrow tests for each changed area and the new packages.
The final normal gates are:

```sh
mise install
mise run check
mise run docs-check
mise run test-integration
mise run test-pi-integration
mise run test-pi-workflow
mise run test-pi-recovery
mise run test-pi-deployment
```

On the authorized Linux/KVM host, with the required Docker/KVM configuration, run:

```sh
mise run test-microsandbox-integration
mise run test-pi-microsandbox-integration
mise run test-pi-microsandbox-workflow
mise run test-pi-microsandbox-recovery
mise run test-pi-microsandbox-deployment
```

Do not run nested Microsandbox qualification inside a Microsandbox Execution Environment.
Deployment smoke uses isolated fixtures and must be run on the appropriate daemon host after inspecting its script.
Retain applicable new-baseline continuation, protected-state, and deployment qualification.
Historical pre-cutover Workflow continuation is not an acceptance requirement.

Use `CONTRIBUTING.md`, `docs/contributors/testing.md`, `docs/contributors/runtime-qualification.md`, and `mise.toml` as the authoritative command references.
Inspect full-stack scripts before running them on a shared host.
Live GitHub tests can mutate real review state, and paid-provider tests have external cost.
They remain opt-in and separately authorized.

## 12. Cutover and documentation

Mariusz accepts restarting every Workflow from scratch if that avoids compatibility-only code.
Do not add translation, dual-schema, old-renderer, or old-request fallback paths solely to continue pre-cutover Workflows or Sessions.
Do not use that permission to remove ordinary current-baseline recovery or continuation.

Preserve forward-only migration discipline.
There is no requirement to rewrite the schema baseline merely because old Workflow continuity is out of scope.
If incompatible execution records require a clean state boundary, document an explicit operator-managed fresh Workflow/execution-state cutover.
Do not silently reset, convert, delete, adopt, or reactivate existing state during startup.
Do not treat deployment credentials, provider registration, or unrelated installation configuration as disposable Workflow data.

There is no automated whole-installation drain facility in scope.
Use the manual quiescence precondition pattern in `docs/operators/upgrades.md:10-17`, originally documented for decision 0042.
Stop old admission and resolve or explicitly stop old execution using the existing lifecycle procedures before cutover.
Old external mutations must not remain active while new state independently controls the same resources.
Link the authoritative operator procedures for backup, upgrades, installation, and protected state rather than copying secret-handling commands.

During implementation, record the accepted extraction and compatibility decisions in `docs/decisions/` using the repository decision-record procedure.
Address ADR 0007 explicitly: its current reducer-injection wording remains accurate for the retained legacy persistence boundary, but must not be presented as the contract of generic execution or MCP.
If extraction changes a documented ownership clause, explicitly supersede that clause through the new record and link both directions.
Do not silently rewrite history or claim the whole code-defined Definition/versioning decision has already been replaced.
Update `docs/contributors/architecture.md` and relevant operator/qualification guidance.
Add Turn request and execution-result checkpoint terminology in the appropriate architecture/domain documentation.
Update terminology only for behavior that actually changes.
The `CONTEXT.md` Workflow Definition and Stage definitions still describe the legacy code-defined graph in phase one; revisit their configurable meaning in phase two rather than documenting an unimplemented feature.
Do not document configurable Definitions as shipped during phase one.
Do not modify `docs/plans/first-iteration.md`.

This file under `docs/plans/` is the authoritative copy of the plan.
Update it here rather than in any earlier planning-session copy.

## 13. Later delivery phases

### Phase two: first configurable coordinator

The [phase-two plan](omnigrex-2.0-phase-2-configurable-coordinator.md) specifies the first configurable Workflow coordinator, its decisions, and its delivery slices.
It replaces the legacy coordinator by hard cutover and starts from a clean schema baseline with a fresh-install cutover (Q1, Q21).
Phase two runs on a long-lived integration branch with slice PRs into it and one PR to main (Q25).
It starts only after phase one passes all of its gates on main; a production release of phase one is not required first (Q27).
The Q numbers refer to the decision index in the phase-two plan.

Explicit phase-two debt from Option B, as delivered on main through slice S11.
Each item names where the debt lives; the [phase-one inventory](omnigrex-2.0-phase-1-inventory.md) sections 3, 4, and 6 list the individual legacy call sites.

Persistence and schema:

- Workflow-keyed platform tables, foreign keys, active-Turn and successor indexes, and owner-specific admission: `agent_turns`, `agent_sessions`, `agent_participants`, and `jobs` carry Workflow and Workflow Attempt keys, and `agent_turns_one_active_workflow_idx` excludes concurrent Turns per Workflow (`internal/store/migrations/000001_baseline.sql`).
- Legacy purpose and outcome enumerations and hardcoded SQL budget limits kept as defense in depth: `agent_turns_purpose_check` and `ci_repair_usage` (`internal/store/migrations/000007_ci_qualified_admission.sql`), the `agent_turn_settlements_workflow_outcome_check` CHECK constraint (`000006_planning.sql`), and `workflow_attempts_failure_budget_check` (`000001_baseline.sql`).
- Generic Work Item and resource persistence and actual non-GitHub production owner support: Workflows are keyed by GitHub repository and Issue identity (`workflows` table, `internal/store/workflow.go`).
- Neutral Turn requests are persisted beside Workflow-keyed Agent Turn rows (`agent_turn_requests`, `internal/store/migrations/000013_turn_requests_and_result_receipts.sql`) and admitted in PostgreSQL only under a legacy owner record (`(*Store).TurnRequests(AgentTurnSpec)`, `internal/store/turn_requests.go`), with the owner's Workflow Attempt, Stage, Purpose, and Agent Profile provenance; a neutral Session owner and Workflow-free request persistence remain phase-two work.
- PostgreSQL `TurnRequests` records a request's intent and capability grant but does not apply them: `admitTurnRequestTx` (`internal/store/turn_requests.go`) launches the admitted Turn with its legacy owner's Agent Profile, and the legacy registrar (`internal/mcp/legacyworkflow/registrar.go`) compiles the owner's Role grant, so the section 8.2 fail-closed grant rules apply only to legacy-compiled grants in phase one.
- The technical execution platform still claims legacy Workflow-keyed Agent Turn leases and stale-runtime stop Jobs, and fences expired or unauthorized executions, through PostgreSQL bindings in `internal/store/turn_execution.go` (`AgentTurnExecution`, `ClaimStaleRuntimeStop`, `ExecutionRecovery`); the legacy Turn source (`internal/agentturn/legacy_turns.go`) still selects repository credentials by Role.

Legacy coordination and result consumption:

- Legacy coordinator policy retained inside Store methods and presentation code: event application, deferred-event replay, CI routing, human-input continuation, planning, closure, retention, and action escalation (inventory sections 3.1 to 3.3), and label and waiting presentation (`internal/store/workflow_github_effects.go`, `internal/store/human_input_presentation.go`).
- The legacy PostgreSQL result consumer and its business finalization transactions: `internal/agentturn/result_consumer.go` with `ConsumeAgentTurnResult` (`internal/store/settlement.go`), `ConsumeRecoveredAgentTurnResult` (`internal/store/recovery_result.go`), and `HandAgentTurnResultToCorroboration` (`internal/store/terminal_corroboration.go`), plus terminal corroboration, revalidation, and redirect scheduling (`internal/store/terminal_corroboration_settlement.go`, `internal/store/terminal_revalidation.go`).
- A structured generic agent outcome-reporting capability and trusted evidence requirements: business outcomes are still inferred by the legacy outcome reconciler from GitHub evidence and legacy terminal tools (`internal/agentturn/outcome_reconciler.go`, `internal/store/terminal_corroboration_checkpoint.go`).
- Legacy Workflow policy still reaches every route through shared Workflow-keyed rows.
  Exhausted result delivery schedules the legacy safety Human Handoff and records a `TERMINAL` Workflow action failure (`AcknowledgeAgentTurnResultDeliveryFailure` in `internal/store/live_result.go`, `continueIrreversibleJobAfterExhaustionTx` in `internal/store/safety_handoffs.go`, `recordResultDeliveryFailureTx` in `internal/store/workflow_action_failures.go`).
  Exhausted stale-runtime stop Jobs of the platform (`AcknowledgeRecoveredRuntimeStopFailure` in `internal/store/mutation_recovery.go`), and stop or mutation-reconciliation Jobs whose final attempt's lease expires (`reclaimExpiredJobsTx` in `internal/store/jobs.go`), escalate through the same Workflow-keyed safety Human Handoff.
  An acknowledged mutation-reconciliation exhaustion (`AcknowledgeAgentTurnMutationReconciliationFailure` in `internal/store/mutation_recovery.go`) instead completes the Job and publishes the exhaustion fact with the recovered result, and the legacy result consumer applies the Human Handoff (`ConsumeRecoveredAgentTurnResult` in `internal/store/recovery_result.go`).
  Recovery barrier completion reads legacy Issue-closure ownership and then retires the recovery instead of publishing it (`completeAgentTurnRecoveryBarrierTx` in `internal/store/recovery_result.go`, `closureRetiresAgentTurnRecoveryTx` in `internal/store/settlement.go`).
  Issue closure and the definition-incompatible Human Handoff retire pending results of every route (`CompleteClosureSettlement` in `internal/store/workflow_acknowledgements.go`, `retireAgentTurnResultForHandoffTx` in `internal/store/workflow.go`), and the definition handoff's retirement expects an executed Turn, so a pending cancelled-before-claim result loses its fence there instead of being retired.

Capabilities and gateway:

- GitHub capability providers are still bound to legacy state: `internal/mcp/github` reaches publication, Change Proposal, and read-target state through registration-bound ports typed with `store.MutationReservation` (`tools.go`), its `Scope` carries legacy Workflow and Role correlation for markers, credential selection, and signatures (`scope.go`), and it selects credential authority through Role Policy (`provider.go`, `reconciler.go`, including `retiredRoleRecoveryAuthority`).
- The reusable clarification group (`internal/mcp/clarification`) is still bound to Workflow-keyed collaboration persistence and the legacy pending-human-input guards through ports backed by the `legacyworkflow` PostgreSQL binding (`internal/mcp/legacyworkflow`).
- Durable reconciliation of mutations left unknown by expired execution has no capability-neutral path: the legacy-Workflow recovery worker (`internal/mcp/legacyworkflow/recovery_worker.go`) drives one GitHub-provider reconciler (`internal/mcp/github/reconciler.go`) that also reconciles clarification and legacy-Workflow tools, its candidate selection hardcodes legacy tool names (`recoveryCandidatePredicate` in `internal/store/mutation_recovery.go`), and the capability hook contract (`internal/mcp/capability.go`) has no reconciliation hook, so any other capability's unknown mutation is rejected as an invalid reconciliation.
- The legacy event envelope's `mcp_capabilities` still come from Role Policy (`BuildEventEnvelope` in `internal/agentturn/envelope.go`) and must follow the registered grant once grants can be narrower than the Role Policy, which requires `PromptRefresh` (`internal/turnexecution/ports.go`) to carry the grant.
- Provider-neutral resource references (section 8.2) are not introduced: phase-one neutral requests carry intent and capability names only (`internal/turnexecution/requests.go`), and resource identity stays in the GitHub-bound providers.

The generic gateway and execution contracts must already be neutral after phase one.
The concrete GitHub provider context, the clarification group's bound persistence, legacy-Workflow tools, and PostgreSQL schema need not be.
Do not postpone removing GitHub/Profile interpretation from the generic `TokenScope` while claiming that gateway extraction is complete.

### Phase three: parallel activations and joins

Introduce concurrent Stages where useful.
Define join membership, review generation, exact revision, cancellation, supersession, partial failure, and shared-resource conflicts.
Retain single-writer Session authority.
Move beyond legacy Workflow-wide SQL constraints only when replacement scheduling and recovery rules are implemented and tested.

### Additional integrations

Implement GitLab or Omnigrex-native UI/API identities and event/action adapters when required.
Their correctness includes authorization, canonical identity, resource association, and recovery, not only parsing another webhook.
These integrations need not wait for parallel scheduling if demand prioritizes them.

The ordering after phase one is a proposed roadmap, not a commitment to implement every illustrated feature.

## 14. Alternatives and reasons for the chosen approach

### Only externalize the current Definition

This would be a smaller change for serial, domain-specific graphs.
It would not meet the independent event-triggered Stage model, arbitrary bindings, or future activation model.
Hardcoded planning, CI, settlement, and persistence behavior would remain.

### Extract only a process launcher

This isolates start/stop mechanics but leaves Session control, capability lifecycle, durable results, and recovery coupled to each coordinator.
It does not satisfy the agreed reusable boundary.

### Fully extract the legacy coordinator into memory-capable repositories

This was the previous plan's Option A.
It provides earlier independent testing of the old coordinator but requires broad changes to SQL-owned business/security policy and a second implementation of its storage semantics.
Mariusz approved Option B after review: preserve the old PostgreSQL-backed coordinator and extract the durable platform boundary.
A later review moved the portable behavior driver to the start of phase two, where its scope can follow the behaviors the configurable coordinator deliberately preserves.
This is a deliberate scope reduction, not a claim that the original independent-legacy-coordinator acceptance test has somehow been met.

### Rewrite the coordinator and execution machinery together

This avoids a temporary legacy adapter but mixes new product semantics with recovery and authority refactoring.
The extraction-first approach gives a behavior baseline and independent platform/gateway tests before changing coordination.
The legacy adapter is a real current application implementation, not a compatibility shim to preserve old state.

### Adopt an existing durable workflow engine immediately

Temporal, Restate, and DBOS are credible sources of durable execution machinery.
They do not supply Omnigrex's Participant/Session ownership, GitHub authorization, scoped MCP, or publication/review evidence.
Repository-configurable authoring would still need a language or interpreter.

Temporal and Restate introduce a separate orchestration service and replay/versioning constraints.
DBOS is worth evaluating for embedded Go/PostgreSQL orchestration, but does not eliminate external-effect reconciliation.
The Open Workflow specification is a useful DSL reference; the investigated Go runner was partial, so specification availability is not proof of a complete durable Go implementation.

This is not a final rejection of these systems.
Phase one should stand on its own merits and reduce domain coupling whichever durable execution machinery or Workflow coordinator is chosen later.
Do not add one in this phase without revisiting transaction ownership and the stated scope.

References from the alternatives investigation:

- Temporal Go messaging: https://docs.temporal.io/develop/go/workflows/message-passing
- Temporal Activity idempotency: https://docs.temporal.io/activity-definition#idempotency
- Restate Go services: https://docs.restate.dev/develop/go/services
- DBOS Go integration: https://docs.dbos.dev/golang/integrating-dbos
- Open Workflow specification: https://github.com/open-workflow-specification/specification
- Go reference implementation: https://github.com/open-workflow-specification/sdk-go#reference-implementation

## 15. Review instructions and acceptance checklist

Review the implementation approach, not a configuration syntax; the phase-two plan owns the Definition format.
Do not assume the eventual configurable coordinator is a DAG or requires internal successor transitions.
Do not require historical Workflow compatibility that Mariusz explicitly waived.
Do not waive new-baseline recovery, Session authority, or external-effect safety.

Evaluate the following questions:

1. Is Option B respected, without accidentally restoring the whole legacy-in-memory rewrite or weakening the durable platform boundary?
2. Can a non-legacy coordinator use the real execution platform and generic gateway with a trivial mutation without constructing the legacy graph?
3. Are the proposed contracts cohesive and minimal, or do they duplicate existing abstractions or expose too much authority?
4. Do checkpoint-plus-job publication and the legacy consumption transaction keep their respective writes atomic without injecting a reducer into the platform?
5. Are result ownership transfer, worker-lease retirement, pending exclusion, restart discovery, route validation, replay, and final acknowledgment coherent?
6. Are any dispatch, mutation, closure, human-input, or control-transfer checks weakened into preflight-only validation?
7. Are both launch/prompt application ports timed, fenced, classified, and tested against the frozen-versus-current input matrix?
8. Does the MCP split cover its neutral ledger, safe per-tool hooks, fail-closed grants, signing before reservation, publication reads, retrieval coverage, and provider authentication?
9. Is Workflow-keyed production persistence accurately described as debt rather than falsely proven neutral by a memory fixture?
10. Is serial execution preserved now without making it an intrinsic requirement of the new service API?
11. Are any work packages unnecessarily broad or missing a safer vertical implementation order?
12. Does phase one provide enough reusable infrastructure for the eventual event-driven coordinator without prematurely implementing that coordinator?
13. Do existing suites plus boundary scenarios cover the legacy behaviors in section 11.1 and every changed seam, without building the phase-two portable driver early?
14. Are repository conformance tests appropriately scoped, and are legacy SQL/security races still exercised with PostgreSQL?
15. Are cleanup branches and retired-Role recovery preserved explicitly rather than accidentally “simplified”?

Report concrete findings with severity, affected contract or source path, a failure scenario, and a recommended correction.
Distinguish correctness blockers from simplifications, naming preferences, and later-phase questions.
Recommend an alternative when a proposed abstraction or transaction strategy is unnecessary or unsafe.
The reviewing agent should not implement changes unless separately asked.

Phase one is complete only when:

- The PostgreSQL-backed legacy coordinator passes the existing integration suites and the boundary scenarios without changing current business policy.
- A non-legacy test coordinator uses the real platform and real generic gateway with a trivial mutation, without a Workflow Definition or GitHub identity, against neutral memory ports.
- Extracted platform/gateway persistence ports pass shared memory/PostgreSQL conformance tests; production owner-schema limitations are explicit.
- Production uses the extracted boundaries.
- Generic runtime and MCP infrastructure do not interpret the legacy graph or business outcomes.
- Technical lifecycle acknowledgments publish durable facts/jobs instead of directly reducing or choosing successors.
- Result ownership, launch hooks, frozen inputs, fresh guidance, fail-closed grants, authority composition, cleanup branches, and replay are covered.
- Current behavior and the supported backend paths pass their applicable qualification gates.
- There are no permanent duplicate writers, hidden fallback coordinators, or compatibility-only historical-state paths introduced by the extraction.

Complete infrastructure-independent legacy coordination is not an exit criterion.
Complete infrastructure-independent configurable coordination remains a phase-two requirement.

## 16. Preparation evidence and limitations

This plan was prepared by read-only repository exploration and discussion with Mariusz.
The current code paths, domain terminology, decisions, test commands, and operator procedures were inspected.
No implementation files were changed and no tests or deployment gates were run while preparing it.
The plan does not establish that the proposed extraction is already implemented, compiled, or qualified.
