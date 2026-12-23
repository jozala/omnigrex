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

## Rationale
Keeping reviews only on GitHub would leave the UI unable to answer a Workflow that waits for one.
Posting a UI Review through an App as a native approval was rejected, because it would claim an approval that no GitHub user gave.

## Consequences
This amends [decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md) in the source of review evidence.
[ADR 0005](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) stays, because GitHub still needs a separate identity for native reviews.
A branch that requires a person's approval still needs one on GitHub.

## Links
- [M8 plan, section 2.5](../plans/m8-native-work-items.md#25-reviews), UI-Q12, Q25, and Q26
