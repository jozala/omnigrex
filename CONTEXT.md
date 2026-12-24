# Omnigrex

Omnigrex coordinates software-development work performed by specialized agents under deterministic workflow control.
This language separates durable work coordination from the runtime-specific mechanics used to execute an agent.

## Work

**Work Item**:
A unit of software-development work, supervised by a human and owned by Omnigrex, optionally mirrored on a Linked Issue.
It belongs to exactly one repository, holds its title and description as revisions, each with its author and time, and is referred to as `W-<n>`, such as `W-12`, from one sequence of the installation.
The number says nothing about Issue numbers, and the sequence may have gaps.
_Avoid_: Task, ticket

**Conversation**:
The one ordered, permanent list of what people, bots, agents, and Omnigrex said about a Work Item, on it and on its Change Proposal, from which prompts are built.
It holds comments, answers, question rounds, human actions, outcome summaries, references to Stage outputs and plan revisions, Human Handoff notices, refusals, and Reviews, but no state changes.
_Avoid_: Issue comments, timeline, activity log, chat

**Question round**:
One or more questions that an agent asks a human together, with a permanent reference such as R3.
The tools and older records call it a clarification round.
A question may offer options, one of them recommended; an answer takes either one text for the whole round, or a chosen option, a text, or both for single questions.
The recommendation is not an answer, and a question that nobody answered stays open.
_Avoid_: Form, survey, poll

**Linked Issue**:
The Issue on the Code Host that mirrors a Work Item: its title, description, and state in both directions, what people say and do, and what agents and Omnigrex say, but no outcome summaries, Stage outputs, or plans.
An Issue belongs to at most one Work Item, and a Work Item has at most one Linked Issue, in its own repository.
_Avoid_: Source Issue

**Code Host**:
The service that holds the repositories, their Issues, and their pull requests, such as GitHub.
_Avoid_: Forge, tracker, Git provider

**Workflow**:
A coordination process that runs on a Work Item, following the Workflow Definition that a person or a Dispatcher started it with.
A Work Item exists without one until someone starts it, which is shown as "not started", and runs one Workflow after another, never two at a time.
_Avoid_: Pipeline, job

**Workflow Definition**:
A repository-owned YAML file `.omnigrex/workflows/<name>.yaml` on the default branch that declares the Stages of one named Workflow with their triggers, outcomes, actions, and budgets.
Each Workflow Attempt runs on an immutable snapshot of it.
_Avoid_: Code-defined Stage graph, deployment workflow, pipeline

**Workflow Attempt**:
A bounded period of autonomous work in a Workflow, pinned to one Workflow Definition snapshot and with its own Stage activation budgets.
A person who starts the Workflow, a resume, or a reactivation begins one, and a Dispatcher begins the first one of a Started Work Item.
An Attempt is ACTIVE until it becomes COMPLETED, moves to Human Handoff, or is cancelled because its Work Item was closed or its Change Proposal merged.
_Avoid_: Run, execution

**Stage**:
A named step of a Workflow Definition that its triggers activate.
An agent Stage runs Agent Turns of the Agent Profile it names; an evaluated Stage runs without an agent: a `github_checks` Stage evaluates the Change Proposal's checks, a `github_merge` Stage merges the Change Proposal's approved head, and a `repository_publish` Stage publishes an Omnigrex-held plan through a Side Pull Request.
_Avoid_: Status, step number, successor

**Stage activation**:
One activation of a Stage by one trigger within a Workflow Attempt: it waits in the Work Item's queue, runs, and normally ends with an Outcome.
One activation is active per Work Item at a time, and each Stage's activations are bounded per Attempt.
_Avoid_: Stage Assignment, purpose, run

**Outcome**:
The named result with which a Stage activation ends: an agent declares it through `complete_stage`, and the coordinator decides it for an evaluated Stage, such as a `github_checks`, `github_merge`, or `repository_publish` Stage.
Each named outcome of an agent Stage maps to a built-in outcome kind whose evidence Omnigrex verifies, and every outcome runs its configured actions.
_Avoid_: Settlement, Turn result, summary

**Stage output**:
The optional long text, such as a plan or a report, that an agent declares with an Outcome beside its summary through `complete_stage`.
Omnigrex records it unchanged with the declaration, publishes it whole as Markdown, and never cuts it; an outcome of kind `plan_published` needs one.
_Avoid_: Agent output, result body, attachment

**Plan revision**:
The Stage output of one `plan_published` declaration with its summary, its number in the Work Item (P1, P2, and so on), and the default-branch commit the Planner's Turn investigated.
Omnigrex numbers revisions and records the commit itself; a later revision never changes an earlier one.
A Work Item's current plan is its latest revision that a `repository_publish` Stage published, or its latest revision when none was published.
_Avoid_: Plan version, checkpoint, requirements brief

**Planned Issue**:
A new Issue that a `github_issue_create` action created from a Work Item's Issue, whose body holds what the action publishes: the Stage output, such as a plan, the summary when the declaration has no output, or only the action's own text; the two Issues link each other.
It starts no Workflow: it becomes a Work Item of its own only when a human adds a binding label to it, and the Work Item it was planned in never moves to it; that Work Item is not its Source Work Item, a term kept for Started Work Items.
_Avoid_: Child Issue, sub-issue, moved Work Item

**Source Work Item**:
The Work Item that started another one.
_Avoid_: Parent

**Started Work Item**:
A Work Item that a Dispatcher created and bound through `create_work_item`; distinct from a Planned Issue, which starts no Workflow.
When its Issue is closed, or GitHub keeps answering that it is gone (as for a deleted or transferred Issue), by the time Omnigrex would bind it, Omnigrex records it as a closed Started Work Item that starts no work instead of binding it.
It can still be bound by a human: removing its binding label and adding it again on its open, readable Issue, such as after the Issue is reopened, binds it in the Workflow it was started into, without a `started_by` check.
A deleted or transferred Issue can never be bound that way.
It may depend on other Started Work Items of the same Source Work Item, which Omnigrex records and shows but does not act on.
Its Issue is shown as a GitHub sub-issue of its Source Work Item's Issue; that is presentation only, and the link that Omnigrex records stays the authority.
Closing its Source Work Item's Issue leaves it open, and its Work Item continues.
_Avoid_: Child, sub-issue, slice

**Pinned plan**:
A plan revision of a Source Work Item, or of one higher in the chain, that a Started Work Item references from its creation.
When a Dispatcher starts a Work Item, Omnigrex pins the source's current plan, if any, and every plan the source pinned, at the revisions the source pinned; a later revision of a source never changes an existing pin, and nothing is copied.
Every Role reads its Work Item's own plan revisions and its Pinned plans through `get_plan`.
_Avoid_: Copied plan, plan version

**`omnigrex_event`**:
A named Workflow event that an outcome or hook action emits, or the built-in `workflow.started`, and that activates the one Stage subscribing to it.
It carries its source activation and Stage as provenance.
An action with `to: source` sends it to the Source Work Item instead, where a trigger with `from: started` subscribes to it, as to the built-in `work_item.closed` that Omnigrex sends when a Started Work Item is closed; no event goes from a Source Work Item to its Started Work Items.
_Avoid_: Transition, successor, webhook event

**Human Action**:
What a person does to a Work Item to move or inform its work, in the same way in Omnigrex and on GitHub: a built-in one, such as starting a Workflow, commenting, answering, or resuming, or a declared one, which a Stage names with `omnigrex_action` and a description and which starts that Stage.
An accepted one stands in the Conversation as its person's; one that is not admissible starts nothing.
Omnigrex tells the person who acts there why, but ignores a command on GitHub whose action does not start ended work again.
_Avoid_: Button, command (only the way to run one on GitHub), manual trigger

**Idle Attempt**:
An ACTIVE Workflow Attempt with no Stage activation active or queued, such as after an outcome that neither emits an `omnigrex_event` nor ends the Attempt, until a human trigger starts its next Stage.
Idle is a presentation of ACTIVE that the Definition's `idle` state indicator shows, not an Attempt state of its own; an Attempt that waits for a human answer is not idle.
_Avoid_: Paused, waiting, IDLE state

**COMPLETED**:
The built-in final state of a Workflow Attempt that an outcome with `ends_attempt: true` reached.
_Avoid_: Merged, done

**Closed Work Item**:
A Work Item that a person closed, in Omnigrex or on its Linked Issue, or that Omnigrex closed after its Change Proposal was merged: no Attempt is active, and nothing starts one.
_Avoid_: Cancelled Workflow, archived

**Dormant Work Item**:
A Work Item that was reopened, in Omnigrex or on its Linked Issue, after it was closed.
Nothing runs on it until a person starts a Workflow or resumes the work, or a reactivating trigger fires; each begins its next Attempt.
_Avoid_: Paused, waiting

**Review**:
One judgement of a Work Item's Change Proposal, by the Reviewer, a person, or a bot: a verdict, approved or changes requested or none, the commit it judged, a text, and inline comments on lines of files.
It is an entry of the Conversation, wherever it was given, and Omnigrex's record of it, not GitHub's, is the evidence of a review outcome.
Its verdict and commit never change, also when the review is edited or dismissed on GitHub.
_Avoid_: Native review (only the review as GitHub holds it), approval (only one verdict)

**Review Cycle**:
One activation of a Reviewer Stage that evaluates the current Change Proposal within a Workflow Attempt.
_Avoid_: Review iteration, feedback loop

**Change Proposal**:
The reviewable set of repository changes produced for a Work Item.
_Avoid_: Patch, branch

**Side Pull Request**:
A Pull Request that a `repository_publish` Stage opens on its own branch, never the Change Proposal.
CI gates, review and push triggers, `github_merge`, and the rule that a merged Change Proposal stops the Work Item ignore it, and a Turn never adopts it.
_Avoid_: Secondary Change Proposal

**Blocking Finding**:
A review finding that must be resolved before a Change Proposal is ready for human review.
_Avoid_: Error, rejection

**Non-blocking Finding**:
A review finding that can remain unresolved when a Change Proposal is handed to a human.
_Avoid_: Nit, suggestion

## Agents

**Role**:
A named set of responsibilities, goals, permissions, and decision boundaries within a Workflow.
_Avoid_: Job title, prompt

**Dispatcher**:
The Role that manages Work Items on the human's behalf.
_Avoid_: Orchestrator, coordinator, lead

**Agent Profile**:
A repository-owned named, versioned set of instructions and configuration that declares the Role performed by an agent.
_Avoid_: Persona, agent definition

**Agent Participant**:
The durable identity of one Agent Profile participating in one Workflow, including its immutable Runtime Profile binding and its Agent Session.
Every Stage and Attempt of the Workflow that runs the Profile reuses it, until retention collects it and the Profile gets a new Participant.
_Avoid_: Role, Agent Session, worker, Stage Assignment, Assignment Generation

**Agent Session**:
The persistent conversational context owned by one Agent Participant and reusable across multiple Agent Turns, Stages, and Attempts that run that Participant.
_Avoid_: Chat, run

**Agent Turn**:
One prompt-response interaction within an Agent Session, including any capability use performed before the response completes.
_Avoid_: Agent Run, invocation

**Turn Request**:
An idempotent durable request to execute an already-authorized Agent Turn in a specific Agent Participant and Agent Session.
Its acceptance does not interpret any business outcome, and its cancellation is a recorded request, not proof that execution stopped.
_Avoid_: Job, prompt, Workflow action

**Execution-Result Checkpoint**:
The immutable technical facts of one Agent Turn execution epoch, published for the coordinator's registered result consumer.
It is not a Workflow outcome and does not by itself release the Agent Session or Workflow for other work.
_Avoid_: Settlement, Turn outcome, result (alone)

**Runtime Profile**:
An immutable, versioned contract describing how an Agent Session is executed and restored.
An Agent Participant retains its exact image, guest platform, and resource contract; qualifying copied state under another image does not rebind the Participant.
_Avoid_: Agent type, container configuration

**Runtime Process**:
A disposable execution of a Runtime Profile that hosts one or more active Agent Turns without owning the durable Agent Session.
_Avoid_: Agent, session

**Execution Environment**:
An isolated set of execution resources hosting a Runtime Process and any repository workloads launched alongside it.
_Avoid_: Agent Session, workspace

**Execution Backend**:
The deployment-selected implementation responsible for provisioning, observing, and terminating Execution Environments.
One installation retains its Backend family, contract version, and storage namespace; selecting another backend requires explicit disposal or a separately implemented migration.
_Avoid_: Agent runtime, Runtime Profile

**Retained Runtime State**:
The agent-specific persisted data required to continue or replay an Agent Session after its Runtime Process is gone.
It excludes disposable credentials and execution snapshots; a complete recovery set also includes the operational ledger and protected Workspace Captures.
_Avoid_: Workspace, tool cache, running process

**Workspace Capture**:
An immutable, consistent observation of a prepared workspace associated with one Agent Turn execution epoch and a specific publication or corroboration operation.
_Avoid_: Live checkout, Agent Session history, Execution Environment snapshot

**Session Continuation**:
The ability to continue an existing Agent Session with its prior context.
_Avoid_: Resume, reload

**History Replay**:
The ability to present previously emitted Agent Session history to a client.
_Avoid_: Session Continuation, transcript restoration

**Agent Event**:
A runtime-neutral observation emitted while an Agent Session is created, continued, or used.
_Avoid_: Log line, transcript entry

## Control

**Orchestrator**:
The trusted Omnigrex application that coordinates Workflows, owns Agent Session control, mediates capabilities, and manages execution and recovery through Execution Backends.
It is distinct from the Runtime Processes that execute Agent Turns.
_Avoid_: Controller (when naming the application)

**Control Owner**:
The single actor authorized to submit the next prompt to an Agent Session.
The actor may be automation or a human; this ownership is distinct from the Orchestrator's role as the control gateway.
_Avoid_: Session mode, operator

**Role Policy**:
The immutable deployment policy that maps a Role to capabilities, credential authorities, runtime hardening, workspace isolation, and human-control eligibility.
_Avoid_: Agent Profile, Workflow transition

**Human Handoff**:
A built-in Workflow Attempt state in which autonomous progress stops and responsibility is explicitly returned to a human, until a human resumes or reactivates the work in a new Attempt.
_Avoid_: Failure, cancellation

**Durable Artifact**:
A human-readable outcome retained with the project so future work does not depend on an Agent Session.
_Avoid_: Agent memory, transcript
