# Your first Work Item

[User guide](README.md) · [Documentation hub](../README.md)

This page leads you from an empty Home page to a merged change.
You do everything in the Omnigrex UI, except the merge, which you do on GitHub.
To work through a GitHub Issue instead, read [the same way through an Issue](#the-same-way-through-a-github-issue).

The page follows the [development Workflow](../repository-owners/development-workflow.md).
A repository with a Workflow of its own can have other Stages.

## Before you start

- Ask your operator for the address of the UI, and sign in as they tell you.
- Ask the repository owner whether the repository is [ready](../repository-owners/connect-a-repository.md#confirm-readiness).
- Choose a small change whose result you can see.

## 1. Create the Work Item

1. Open the UI, and choose **New Work Item** in the navigation.
2. Write a **Title** and a **Description**.
3. Choose the **Repository**.
4. Choose the **Workflow** `development`, so that the work starts at once.
5. Leave **Create a new Issue for it** alone, if you see it: you need no Issue.
6. Choose **Create Work Item**.

The description is what the agents work from, and Markdown works in it.
Say what is wrong, what you want, and how you will know that it is done:

```markdown
The setup guide does not mention the configuration file, so new contributors get stuck.

Tell them where the example configuration is and where to copy it.

It is done when:
- the setup guide links to the example file,
- it says where to put the copy,
- it shows no secret value.
```

The Developer starts to implement at once, so decide the important questions before you start.
If you want to agree on a plan first, see [Planning](planning.md).

You are now on the page of your Work Item, which has a reference such as `W-1`.
If the Workflow could not start, a message in place of the form says why and links to the Work Item.
Follow the link, and choose the Workflow under **Start a Workflow** once the reason is gone.

## 2. Follow the work

The top of the page says how far the work is, and "Nothing needs you now." while it goes on without you.
The page updates by itself.

| State | Stage | What happens |
| --- | --- | --- |
| Running | `development` | The Developer writes the change and opens a Pull Request, which then appears as **Change Proposal** |
| Running | `ci` | Omnigrex waits for the checks of the Pull Request |
| Running | `ci_fix` | The Developer repairs failed checks |
| Running | `review` | The Reviewer reads the change |
| Running | `review_fix` | The Developer works on what the Reviewer or a person asked for |

The **Timeline** further down tells everything that people and agents said and did.
You do not have to watch: when somebody is needed, the Work Item appears on **Home** under **Needs you**.

## 3. Answer a question

An agent that needs a decision asks, and the state becomes **Waiting for input**.

1. Choose **Answer** at the Work Item on **Home**, which leads to the questions on its page.
2. Choose an option for each question, or write your own answer.
   An option that the agent recommends is marked, and nothing is chosen for you.
3. Choose **Send answers**.

You may leave questions open: the page names them and asks you before it sends the rest.
The agent goes on as soon as your answers arrive.

If you want to tell a working agent something without being asked, write it under **Write** and choose **Send instruction**.
See [Questions and instructions](clarification.md) for more.

## 4. Help when the work stopped

If an agent is blocked, or repairs did not help after a few tries, the state becomes **Human Handoff** and nothing runs.

1. Choose **Resume** at the Work Item on **Home**, and read the cause under **Resume the work**.
2. Remove the cause, or decide what the agent asks for.
3. Write what the agent should know into **Note for the agent**.
4. Choose **Resume**.

The work goes on where it stopped.
[Human handoffs](human-handoffs.md) explains the causes and who can help with each.

## 5. Look at the result

When the Reviewer approved the change, the state becomes **Completed**, and Home lists the Work Item under **Needs you** because it now waits for you.
Its page says what is next: a person merges the Pull Request on GitHub, and Omnigrex then closes the Work Item.

1. Choose the button to open the Pull Request, such as **Open Pull Request #7**, to read it on GitHub.
2. Look at the changed files, the checks, and the Review.

If something is missing, choose **Ask for changes**, say what, also on single lines, and submit the Review.
The dialog says before that this starts the Stage `review_fix`: the Developer reads your Review and goes on with the same Pull Request, and the checks and the Reviewer follow.
Each such Review starts agents, which costs tokens.
An approval and a Review that only comments start nothing.
If the dialog says that a request for changes starts nothing either, your repository has [another Workflow](../repository-owners/development-workflow.md#when-a-person-requests-changes): choose **Resume** after it.

## 6. Merge on GitHub

Merge the Pull Request on GitHub, as you merge any other.
If GitHub asks for an approval first, a person gives it on GitHub: **Approve** in the UI is only a comment there.
A few moments later the Work Item is **Closed** and no longer under **Needs you**.
You have delivered your first Work Item.

If it is not closed after a few minutes, choose **Close** on its page; see [After a merge](workflow-and-labels.md#after-a-merge).

## The same way through a GitHub Issue

This way needs [GitHub collaboration](../operators/github-collaboration.md), which your operator can turn off, and write permission in the repository.
The Work Item is the same: people can use the UI and the Issue side by side.

1. **Create and start**: write an Issue with the same content as above, and add the label `omnigrex:workflow:development`.
   Omnigrex creates the Work Item and links the Issue to it.
   If it cannot start the Workflow, it removes the label and says why in a comment.
2. **Follow**: the label of the Issue tells the Stage: `omnigrex:developing`, `omnigrex:waiting-for-ci`, or `omnigrex:reviewing`.
3. **Answer**: with `omnigrex:waiting-for-input`, look for the comment with the questions, and answer it in a new comment that starts with `/omnigrex answer R1`.
   An ordinary comment is not an answer.
4. **Resume**: with `omnigrex:needs-human`, read the comment that explains the cause, write what the agent should know as a comment, and add the label `omnigrex:run`.
5. **Review and merge**: with `omnigrex:pr-ready`, read the Pull Request and merge it.
   Omnigrex then closes the Work Item and the Issue.
   If something is missing, request changes in a review of the Pull Request, which starts the Developer again.

[Commands and labels](commands.md) lists every label and command.

Next: [The Omnigrex UI](omnigrex-ui.md).
