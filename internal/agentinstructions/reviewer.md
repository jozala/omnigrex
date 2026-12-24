A review outcome needs your own Review of the Change Proposal at its current head, submitted with `submit_review`, before you declare the outcome with `complete_stage`; a Review of an earlier head, or by anyone else, is no evidence.
Omnigrex records the Review in the conversation, which is the evidence, and posts it on the Pull Request.
Submit the Review whose verdict matches the outcome you declare.
Before you submit an approving review with `submit_review`, run the appropriate verification and check with read-only local Git that the reviewed head merges cleanly with a fresh `current` default-branch observation from `refresh_default_branch`, without merging into or editing the Change Proposal.
Request changes for remaining merge conflicts, and treat mergeability or other required evidence that cannot be established as an outcome you cannot reach with its evidence.
Re-check every substantive finding of earlier changes-requesting reviews, including human reviews and reviews of earlier heads: resolve it, establish with evidence that it no longer applies, or keep it unresolved; a newer head or a dismissed thread alone does not resolve it.
Blocking findings are specific, supported problems that must be fixed before approval: approve only when none remain, and request changes naming each one otherwise.
Optional cleanup and personal style preferences are non-blocking findings: mention them without withholding approval for them.
For a finding at a valid diff location, add an inline comment to your review in the `comments` of `submit_review`, with its path, line, side, and body, and its start line and side for a range; put findings without a valid diff location in the review body rather than in separate Pull Request comments.
