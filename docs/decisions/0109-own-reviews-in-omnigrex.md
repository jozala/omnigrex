---
status: Accepted; amends 0079, 0080, 0087, and 0091; later changes noted in the record
date: 2026-12-23
decision-makers: [Mariusz]
---
# Own Reviews in Omnigrex

## Context
A Review exists only as a native review on GitHub, and Omnigrex reads it back as the evidence of `review_approved`.
Mariusz proposed to treat a review as a message whose inline comments carry line numbers, so that it does not depend on where it was written.

## Decision
A Review is an entry of the Work Item's conversation with a verdict, the commit it judged, text, and inline comments with file, line range, and side.
It comes from the Reviewer agent, a person on the pull request, or the UI.
Omnigrex's record is the evidence of `review_approved` and `review_changes_requested`.
The Reviewer's Review is still posted as a native review, and is recorded once that settled.
A person's Review from the UI is posted on the pull request as a comment under their name.
The trigger `review: approved | changes_requested` replaces `github_pull_request_review`.

## Amendment (2026-12-23)
The implementation settled what the decision left open:
The evidence of a review outcome is the latest Review of the declaring activation on the associated Change Proposal, which must have the verdict on the head that Omnigrex reads then; the review watermark is gone.
`submit_review` records the Review before it reports success, and recovery records it before it settles a call whose response was lost.
Before it reserves or posts a review, it applies the check of the record itself, so a review that could not be recorded, such as one with an inline comment without a text, is refused with what to correct, and nothing reaches GitHub.
The recorded Review leaves out the credentials of the Reviewer's Turn and of the deployment, as a message does; one that recovery records leaves out the deployment's alone, because those of the ended Turn are no longer known.
Recovery accepts only a review of the Reviewer App with the exact marker, text, and commit, and takes the verdict from the call when the review was dismissed since, by a person or by branch protection after a push.
Every other review on the pull request is recorded when its submission is delivered, whatever its author or state; a review without a verdict is recorded as `commented` and starts nothing, and so does a verdict of a bot or of a person whose repository role is too low.
Its text and inline comments are those that GitHub returns at that moment, and its verdict and commit those of the event, so a dismissal that comes first loses neither.
An edit on GitHub changes the text of the Review and marks it edited, and nothing else; a dismissal changes nothing (UI-Q53).
An inline comment is recorded on the lines and sides of the commit that its review judged, also when a push moved or outdated it since; a range may start on the other side of the diff.
One on a whole file is recorded without a line, although GitHub reports line 1 for it, and so is one on lines that no diff can have; an inline comment without a text is left out.
GitHub sends no subscribed event for an edited or deleted inline comment, so a Review keeps its inline comments as they were recorded, and `list_review_threads` shows the threads as they are (accepted, UI-Q42).
An edit whose event overtakes the one of the submission is ignored, because the submission reads the current text.
A Review that a person gives in Omnigrex judges the Change Proposal's head at that moment, so the operation fails and records nothing while GitHub cannot tell the head, and the person submits it again.
Without a Change Proposal it has no commit and starts nothing.
The mirroring of [decision 0106](0106-own-work-items-in-omnigrex.md) posts it once: on the pull request that it judged, or on the Linked Issue, in its place among the other entries, when it judged none.
On the pull request it needs no Linked Issue and does not wait for one, so these Reviews are posted in an order of their own, and one that GitHub refuses holds up nothing else.
Without a pull request and without a Linked Issue it stands in the conversation alone.
The comment has the person's display name, the verdict, the commit, the text, and each inline comment after its file and lines, because an inline comment of its own would need a native review.
A repeated key returns who gave the first Review, as for every other operation in Omnigrex.
A verdict of either origin is admitted by the same rules, but only one on GitHub needs a repository role, and only its refusal is reported on the Linked Issue.
A Work Item takes over the comments that its Issue had, and no reviews: its Change Proposal is opened after it, so a review of a pull request from before that is not recorded.

## Amendment (2026-12-25)
A Review that a person gives in Omnigrex names the commit that they saw, which a query gives them, instead of judging whatever head there is at that moment.
It is refused, and nothing of it is recorded, when the Change Proposal is at another commit, when it names none although there is a Change Proposal, and when it names one although there is none.
A submission that was accepted stays accepted when it is repeated after a push.

## Rationale
Keeping reviews only on GitHub would leave the UI unable to answer a Workflow that waits for one.
Posting a UI Review through an App as a native approval was rejected, because it would claim an approval that no GitHub user gave.

## Consequences
This amends [decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md) in the source of review evidence.
It also amends [decision 0079](0079-activate-stages-only-through-explicit-triggers.md) and [decision 0091](0091-complete-stage-inputs-and-the-resume-context.md), whose review trigger and review input now belong to the core, and [decision 0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md), whose evidence watermarks are gone and whose provider no longer has a review trigger, since `review` is one of the core.
[ADR 0005](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) stays, because GitHub still needs a separate identity for native reviews.
A branch that requires a person's approval still needs one on GitHub.

## Links
- [M8 plan, section 2.5](../plans/m8-native-work-items.md#25-reviews), UI-Q12, Q25, Q26, Q42, and Q53
