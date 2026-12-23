---
status: accepted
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

### What the implementation settled (2026-12-23)

The evidence of a review outcome is the latest Review of the declaring activation on the associated Change Proposal, which must have the verdict on the head that Omnigrex reads then; the review watermark is gone.
`submit_review` records the Review before it reports success, and recovery records it before it settles a call whose response was lost.
Recovery accepts only a review of the Reviewer App with the exact marker, text, and commit, and takes the verdict from the call when the review was dismissed since, by a person or by branch protection after a push.
Every other review on the pull request is recorded when its submission is delivered, whatever its author or state; a review without a verdict is recorded as `commented` and starts nothing, and so does a verdict of a bot or of a person whose repository role is too low.
Its text and inline comments are those that GitHub returns at that moment, and its verdict and commit those of the event, so a dismissal that comes first loses neither.
An edit on GitHub changes the text of the Review and marks it edited, and nothing else; a dismissal changes nothing.
An inline comment is recorded on the lines and sides of the commit that its review judged, also when a push moved or outdated it since; a range may start on the other side of the diff.
One on a whole file is recorded without a line, although GitHub reports line 1 for it.
GitHub sends no subscribed event for an edited or deleted inline comment, so a Review keeps its inline comments as they were recorded, and `list_review_threads` shows the threads as they are (accepted, UI-Q42).
An edit whose event overtakes the one of the submission is ignored, because the submission reads the current text.
A Review that a person gives in Omnigrex judges the Change Proposal's head at that moment, so the operation fails and records nothing while GitHub cannot tell the head, and the person submits it again.
Without a Change Proposal it has no commit and starts nothing.
A verdict of either origin is admitted by the same rules, but only one on GitHub needs a repository role, and only its refusal is reported on the Linked Issue.
A Work Item takes over the comments that its Issue had, and no reviews: its Change Proposal is opened after it, so a review of a pull request from before that is not recorded.

## Rationale
Keeping reviews only on GitHub would leave the UI unable to answer a Workflow that waits for one.
Posting a UI Review through an App as a native approval was rejected, because it would claim an approval that no GitHub user gave.

## Consequences
This amends [decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md) in the source of review evidence.
[ADR 0005](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) stays, because GitHub still needs a separate identity for native reviews.
A branch that requires a person's approval still needs one on GitHub.

## Links
- [M8 plan, section 2.5](../plans/m8-native-work-items.md#25-reviews), UI-Q12, Q25, and Q26
