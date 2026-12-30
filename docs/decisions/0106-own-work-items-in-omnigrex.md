---
status: Accepted; amends 0083 and 0087 and supersedes ADR 0001 in part; the offered repositories amended by 0117; later changes noted in the record
date: 2026-12-23
decision-makers: [Mariusz]
---
# Own Work Items in Omnigrex and mirror them on an optional Linked Issue

## Context
[ADR 0001](../adr/0001-separate-visible-workflow-and-execution-state.md) makes GitHub the source of truth for Work Items, and [decision 0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md) gives a Work Item one provider that owns its identity.
So no Work Item can exist without a GitHub Issue, and no other place can be the main one to work with it.
Mariusz wants the Omnigrex UI to become that place, with GitHub Issues as an option that the operator chooses.

## Decision
Omnigrex owns every Work Item: its reference `W-<n>`, repository, title, description, conversation, and state.
GitHub has two separate concerns.
As the Code Host it holds the repository, Workflow Definitions, branches, pull requests, checks, and merges, and every Work Item needs it.
As a collaboration integration it mirrors a Work Item on at most one Linked Issue, and one deployment setting turns it off.
An Issue belongs to at most one Work Item.
Human messages and actions, agent messages, question rounds, and Human Handoff notices are always mirrored, while outcome summaries and plans need a `github_comment` action.
Mirroring runs beside the Workflow, and its failure never stops work.
A Definition may always use GitHub collaboration kinds; they are skipped for a Work Item without a Linked Issue.
The database starts from a new baseline, as in [decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md).

## Amendment (2026-12-23)
The implementation of mirroring settled what the decision left open:
Omnigrex always mirrors the notice of a Human Handoff with its cause and what the blocked agent reported, so the shipped Workflows no longer post it with a `github_comment` in `on_handoff`; a Definition may still add a comment that says something else.
A title, a description, and a state are written as they are now and not as a queue of changes.
The title and the description are each on their own, by one rule for what a webhook tells and for what Omnigrex finds on the Issue when it writes: a text that was changed on one side only stands, whatever the times say, and when both sides changed it, the last write wins by the times that are known, and GitHub's text wins a tie within one second.
The text that loses stays as a revision before the one that won, whoever wrote that one, and also when it was replaced before Omnigrex heard of it, so Omnigrex keeps every text that it learned of.
A due write always looks at the Issue first, and when a webhook overtakes its response, the next write looks again instead of trusting either.
A closing or a reopening in Omnigrex stands until Omnigrex sees it on the Issue: it undoes an opposite act there meanwhile (accepted, UI-Q42), and the response to a write does not decide when Omnigrex heard of the Issue since.
State changes by Omnigrex's own Apps are not ignored, because a merge by a `github_merge` Stage closes the Issue as such an App.
An Issue that waits for its reopening counts as open for a `github_merge` Stage and for a binding, also after the reopening was given up.
A secret that a person wrote on the Issue stays there until somebody removes it there or edits that text in Omnigrex, which writes it without secrets.
A write follows GitHub's redirect only to the same path of the same repository, so a renamed repository keeps working, and nothing reaches the repository to which an Issue was transferred.
Every token that Omnigrex uses for a Work Item is limited to the ID of its repository, so nothing reaches another repository that took over the old name of a renamed one either; an entry that is due before Omnigrex learns the new name can be given up and then stays off the Issue.
The comment of an entry is found again by the entry's kind and operation, and not by its position, which a restored database gives to another entry.
Closing a Work Item asks GitHub nothing: the Change Proposal that an action needs and the Work Item has not recorded is looked for when it is the action's turn.
Recording an entry is what posts a message or a question round: the agent's call succeeds then, the comment follows, and a waiting label may show before the comment with the questions.
A temporary failure is tried again with growing pauses and holds back the later entries of its Work Item for the same place, so Reviews on the pull request and entries on the Issue do not wait for each other; a definite refusal, or the last try, gives the entry up and goes on, and the failure shows on the Work Item until mirroring works again.
Comments, answers, amendments, steering, edits, closing, reopening, and asking for a new Issue need nothing from GitHub, except that a new Issue in a repository that Omnigrex does not have among the installed ones asks GitHub first (amended 2026-12-25).
Linking an existing Issue does need it: one that does not exist, is closed, is a pull request, or belongs to a Work Item is refused, and while GitHub cannot be read, linking fails (status 503 in an outage, and 500 for a missing permission, see [decision 0111](0111-serve-the-ui-behind-an-authentication-proxy.md)); nothing changes in either case (amended 2026-12-25).
So does an action that starts a new Attempt, such as a resume, because it runs the Definition of the default branch, and one whose Stage works on the Change Proposal (amended 2026-12-25: a queued Stage that waits with a revision of the Change Proposal no longer makes other actions need GitHub); Mariusz decided that while GitHub cannot be read, such an action shows an error, changes nothing, and can be repeated under its key (UI-Q41).
Editing, closing, reopening, and asking for or linking an Issue act once under their key, as the actions of [decision 0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) do: a repeated one changes nothing and returns who acted first.
An edit that changes nothing leaves no trace and keeps its key free.
A question round that shows a credential of its own Turn is refused, because it is posted when nobody holds that credential any more; a message is recorded without it.
The following cases take the simple option (accepted, UI-Q42).
A person who runs an action on a Work Item in a state that an action before a restore of the database already found runs it under the same idempotency key, so the Issue keeps the comment from before the restore, and only the conversation shows the new action and its note.
An entry or a write that was given up is not caught up, though the next write of the title, description, and state carries the current ones.
A comment that somebody writes or edits between the read of an existing Issue and its linking, or on a created Issue before Omnigrex recorded it, does not enter the conversation.
A closing of an existing Issue between that read and the linking is missed when its webhook comes before the linking too: the Work Item stays open until the state of either side changes again.
A message that recovery records after a crash loses only the deployment's credentials, and not those of its ended Turn.
A quoted original body that leaves no room under GitHub's limit is cut with a note.
A person on GitHub who writes exactly the same text as one that waited in Omnigrex and was replaced there since is taken for Omnigrex's own write of it, so no revision names that person.
A losing text that Omnigrex read on the Issue before the webhook that names its author keeps an unknown author.
GitHub tells when an Issue last changed and not when its text did, so when both sides change the same text within the delay of a webhook and something else touches the Issue meanwhile, the older of the two texts may win; both are revisions.
When the response to Omnigrex's write of a text is lost, somebody puts the earlier text back on GitHub before the retry, and the webhook of that comes after the retry, Omnigrex's text wins; GitHub keeps the edit in its history.

## Amendment (2026-12-24)
A Workflow creates Work Items in Omnigrex too, with `work_item_create` or a Dispatcher's `create_work_item`, and an Issue follows by mirroring when the Work Item they come from has one at that moment (UI-Q29, Q31, Q51).
The new Issue names the other one in the block that Omnigrex adds, becomes its sub-issue, and gets the labels that the action or the call names.
A sub-issue that GitHub refuses for good is given up without giving up the link of the Issue, and is tried again only when the created Work Item gets a title or description that the Issue lacks, or is closed or reopened in Omnigrex, or closed after a merge; closing or reopening the Issue on GitHub does not.
The same holds for an Issue whose creation was given up, which is also tried again when somebody asks for the Issue again.
Issues that wait at once are created in the order of their Work Items, so that a "Depends on" line can name an Issue; it names `W-<n>` when that Work Item has none.
An action that writes the description that the Work Item already has adds a revision too, which repeats the author, so a retry of the action is recognized and leaves what a person wrote since.
`create_work_item` starts nothing when its Turn's activation ended, by a closing or a Human Handoff, before the one write that creates the Work Item.
One rare case takes the simple option (accepted, UI-Q42).
A binding label that a person adds to a created Issue before Omnigrex recorded its number binds the Issue to a new Work Item; the created one goes on without an Issue and shows the failure.

The deployment setting that turns GitHub collaboration off is `OMNIGREX_GITHUB_COLLABORATION`, `on` by default (UI-Q13, Q42, Q49).
While it is off, Omnigrex treats every Work Item as one without a Linked Issue: it reads and writes no Issue, Issue comment, or label, and refuses to create or link an Issue, while the stored links stay.
The Code Host is not concerned: pushes, reviews, checks, and merges count, a comment on a pull request becomes an entry, and a person's Review in Omnigrex is posted on the pull request; labels and commands on it do nothing and are logged (UI-Q26, Q52).
Nothing is caught up when it is on again: what waited to be mirrored is retired while it is off, and what happens on either side then never crosses by itself.
The next edit of a text in Omnigrex writes the title and the description to the Issue, and the Work Item takes over a text that only the Issue changed meanwhile, by an unknown author.
An edit on the Issue tells Omnigrex only the text that was edited, so another one that was missed stays unknown until Omnigrex writes.
When both sides changed the same text meanwhile, the last write wins as always, so the Work Item's text can lose and stay in its history.
A Work Item and an Issue of which only one was closed or reopened are left apart, which Omnigrex records without reading the Issue, from the webhooks and from what people close and reopen in Omnigrex meanwhile.
This is another record than that of a state which waits to be written: it asks for no write, an edit of a text leaves it, and neither a merge Stage nor a state that was deferred takes the difference for a new closing.
A state that still waited to be written, or was given up, when it was turned off becomes left apart too, and is never written by itself.
A person's closing or reopening of the Issue then applies the state that the Issue has at that moment to the Work Item.
A label or a command that starts an Attempt, such as a binding label on the Issue, or `omnigrex:run` on the Issue or on the Change Proposal, goes by that state too: on an open Issue it reopens a closed Work Item, and on a closed one it starts none.
A review, a push, and what a person does in Omnigrex go by the Work Item alone.
An Attempt that is active goes on whatever the Issue shows, so what a permitted person asks of it on a closed Issue counts, as an answer there does.
Closing or reopening the Work Item in Omnigrex, and the closing after a merge, write the state to the Issue as always.
A missed webhook leaves that record wrong until one of these acts, so a merge Stage may end a Work Item for a closing that Omnigrex never heard of (accepted, UI-Q42).
So does a state that waited when it was turned off although the Issue had it already, such as after a closing and a reopening while GitHub failed (accepted, UI-Q42).
A Turn that was requested before the switch keeps the Issue that its request names, so its pull request may still close that Issue with `Closes #N`, and its recovery finds what it did.
A Workflow with `close_on_merge: false` that starts while it is off leaves an older `Closes #N` in the pull request, so a merge after it is on again closes the Issue and the Work Item (accepted, UI-Q42).

## Amendment (2026-12-25)
Omnigrex offers for new Work Items the repositories in the installations of the Developer App, and no configuration names them (UI-Q4).
[Record 0117](0117-limit-the-github-accounts-of-an-installation.md) amends this with a setting that limits the accounts.
It reads the whole list at its start, every hour, and on every webhook about an installation, and replaces the stored one, instead of adding and removing what a webhook names: so neither the order of the webhooks nor a lost one matters for longer than an hour.
A read that fails changes nothing: Omnigrex starts and works with the last list, and reads again after a minute.
When a single installation fails, only the repositories of its account stay as they were, so that one that fails for good holds up no other.
A repository that is no longer in the list keeps its Work Items.
That a repository is missing in the list is never a reason by itself to refuse what a person asks for there, since the list can be an hour old and may lack an account that GitHub did not list.
Omnigrex then asks GitHub for its credential of the repository, which GitHub gives only where Omnigrex is installed: with one the write goes on, and the list is read again.
A read that fails after that, such as in a repository without a commit, never says that Omnigrex is not installed.
When GitHub says that Omnigrex is not installed there, or gives no credential while the list was read completely, the write is refused with "Omnigrex is not installed on" the repository.
When GitHub cannot be read and the list was not read completely, linking, starting, and creating a Work Item fail as the outage or the missing permission that it is, and a new Issue is accepted and created later.
The list is complete for an account once the running Omnigrex read its repositories, and until GitHub gives a credential for a repository that the list lacks; an account whose repositories it could not read yet is the only one that has a gap.
The page of a Work Item reads nothing from GitHub, so it says "not installed" from a complete list only, and stops when anything that was read for a person, such as its actions, found the repository.
A person's creation of a Work Item is one submission, whose key and content give the Work Item its identity.
A repetition finds that Work Item and does what the first one could not, such as the start of the Workflow after GitHub was away.
The same key with other content is another submission, so nobody adds a start or an Issue to the Work Item in the name of the person who created it.
The Work Item stays when its start or its Issue fails, and the result tells what did not happen.
A default branch with an invalid Definition offers no Workflow and shows the reason, since one invalid Definition stops all of them.

## Rationale
A UI that posts to GitHub on a person's behalf would only add a layer on top of GitHub.
A second provider beside GitHub would keep a Work Item in one place and rule out continuing it in the other.
Several Work Items on one Issue were rejected because commands, status labels, and the closing reference of a pull request would not say which one they mean.

## Consequences
This supersedes the part of ADR 0001 that makes GitHub the source of truth for Work Items, findings, and handoffs; PostgreSQL stays the execution ledger.
It amends [decision 0083](0083-own-workflow-states-and-project-them-on-github.md): Omnigrex posts the notice of a Human Handoff itself, which was the task of a hook action, and the Change Proposal of an action is resolved when it is the action's turn.
It amends decision 0087, as decision 0108 does: the neutral boundary stays, and a Work Item has a Code Host and an optional integration instead of one provider.
Omnigrex's database becomes the only complete record of a Work Item, so its backup matters more than before.
Activity missed while the integration is off is not caught up.

## Links
- [M8 plan](../plans/m8-native-work-items.md) and [design record](../plans/native-work-items-and-ui-design-record.md), UI-Q1 to Q5, Q13 to Q18, Q26, Q27, Q29, Q31 to Q33, Q41 to Q43, Q49, Q51, and Q52
