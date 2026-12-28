# Acting in Omnigrex itself

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

In the [Omnigrex UI](omnigrex-ui.md) people create Work Items, start Workflows on them, edit their title and description, and create or link their Issue.
On the page of a Work Item they also run the [actions that its Workflow declares](workflow-triggers.md#declared-actions), resume, close, reopen, and give [Reviews](work-item-conversation.md#reviews), and they answer question rounds, comment, give instructions, and amend what they said.
Where the reference speaks of a person who acts in Omnigrex, it means that UI.
[The Omnigrex UI](../users/omnigrex-ui.md) shows people where they find all this.
Everyone whom the proxy lets in may do all of it; Omnigrex checks no role on GitHub.

A new Work Item needs a repository [where the Developer App is installed](../operators/github-apps.md) and a title, and takes a description, a Workflow to start, and a new Issue.
The person who creates it is its creator.
It stays when its Workflow or its Issue is refused or GitHub cannot be reached: the page says what did not happen, and the person does it on the page of the Work Item.
On Home, a Work Item that nobody started is only under "Other Work Items", with the state "Not started".

The page of a Work Item starts a Workflow on it.
Before the first one, it says why when none can start now; afterwards it offers a start only while one is possible, which none is while an Attempt is active or after the merge.
Both pages offer only the Workflows whose [`started_by`](started-work-items.md) admits a person, and the one that a Dispatcher started the Work Item into, which a person may start over.
While the Definitions of the default branch are invalid they offer none and show the reason.
The Definitions are read from GitHub, so while GitHub cannot be reached no Workflow can be started, and the page says so where one could start otherwise.

An edit of the title or the description replaces only what the person changed, and the last write wins.
A credential of the deployment shows as `[REDACTED]`, so saving an edit of such a text replaces the credential.

A Work Item without a Linked Issue gets a new one, or takes an open Issue of the same repository by its number, which must belong to no other Work Item; see [mirroring](work-item-conversation.md#mirroring-to-the-linked-issue).
A closed one gets none, and the page says so.
With GitHub collaboration [off](../operators/github-collaboration.md), the UI offers nothing about Issues.

While the Work Item needs a person, a panel at the top of its page holds the next step: the answers to a question round, a resume, the choice of a declared action, the merge, or the closing.
Everything else that a person can do stands in the side column.
When the Work Item changes, the page reads again what a person can do.
Until it has that, the actions keep their place but are disabled, without what the page said before about their reasons, warnings, and Stages.
A Review can be opened and written meanwhile, but not submitted.

Each declared action has a button with its name and its description.
In the panel, a required text has its field beside the button, and **Add a note** opens the field for an optional one; in the side column, the button opens the field first, and a second click sends the text.
One that is not possible now is disabled and says why.
One whose Stage used up its [budget](workflow-triggers.md#the-activation-queue) stays possible, and says beside the button whether it hands the work off or [starts another Stage](workflow-triggers.md#routing-an-exhausted-budget), and which running Stage it stops.
When Omnigrex accepts an action or a Review while another Stage runs or waits for input, what it starts waits in the [activation queue](workflow-triggers.md#the-activation-queue), and the page names the Stage that it waits for.
The page says before and after the click that it does not start if the work ends or stops first.
An action whose Stage evaluates the checks of the Change Proposal, and a Review, are of one commit, and the page says that they do not start either if the Change Proposal has a new commit by then.
In a Human Handoff the panel shows why the work stopped, and below that Resume, which takes an optional note for the agent.
Closing cancels an active Attempt, as closing the Linked Issue does, so the page asks before it closes a Work Item with one.
When two people see the same Work Item and use the same one of these buttons, start the same Workflow, or both want its Issue, it happens once, and the second one learns who did it.
While GitHub cannot be read, only what needs it is not possible, and the page says so and why: starting a Workflow, linking an Issue that exists, resuming, reviewing, and an action whose Stage works on the pull request.
It tells the person to try again later during an outage only; when GitHub refuses Omnigrex the access, whoever runs Omnigrex has to act.
Closing, reopening, asking for a new Issue, and the other actions of an active Attempt still work.
What an action starts waits for GitHub for about two hours, and then the Work Item moves to Human Handoff.
Without an active Attempt, the default branch tells which actions there are, so the page then says that they are missing.
While nobody can tell which commit a Review judges, the page says that, and not that a Review would start nothing.

An open question round has its form in the panel, with a button for each option and a field for words of your own, and the timeline keeps its questions.
One submission answers the round: before it leaves a question out, the page names the unanswered ones and asks, and the agent then learns that they are open.
It needs an answer to at least one question.
A comment is accepted in every state, and an agent reads it when its next work starts, which none does after the merge.
An instruction and an amendment do what [`/omnigrex steer` and `/omnigrex amend`](../users/clarification.md) do.
While no agent would read an instruction, the page has no button for it and says why, and it disables the button for an amendment that no agent would read.
An amendment goes to the agent that the amended input was for, and an answer to the one that asked.
When that agent does not run or wait now, Omnigrex accepts them, and the page says that the agent reads them when it next runs.
After the merge every answer, amendment, and instruction is refused, in Omnigrex and on GitHub, also while an agent runs: it reads what people send only in its next Turn, which does not start any more, so it keeps the outcome that it declares now.
Once the Attempt in which an answer was given has ended, an amendment of that answer is refused, as an answer to a question of that Attempt is.
Input for an agent that never runs again on the Work Item is refused as well, such as the amendment of an instruction after another Workflow started; after a resume of the same Workflow the agent usually is the same, and reads it.

Once an answer was accepted, the round has no form any more; when two people had it open and both send one, the agent gets both.
With a [Linked Issue](work-item-conversation.md#mirroring-to-the-linked-issue), all that people do and write in Omnigrex appears there under their names, but a [Review](work-item-conversation.md#reviews) goes on the pull request when there is one.

What Omnigrex refuses changes nothing, and the page says why and shows the Work Item as it is then.
The page keeps what the person wrote until Omnigrex accepted it, also for an action that is not possible any more and answers to a round that waits for none, which then stand in the side column, but loses it when the person leaves the page.

A Work Item stays when Omnigrex is uninstalled from its repository, but nothing on it that needs GitHub is possible then, nor a new Issue, and the page says why.
After it is installed again, the page may still say so for a moment when GitHub's message about that was lost; it corrects itself once it has read what you can do from GitHub.
