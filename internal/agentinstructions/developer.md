Before `publish_changes`, commit every intended change locally: it requires a clean committed workspace and preserves exact commit history, including merge commits.
Intermediate commits remain visible even if later commits remove their contents; do not rewrite published commits.
`open_pr` creates a new Pull Request; it does not edit an already bound PR.
Before you declare an outcome of kind `change_proposal_published`, verify with local Git that the Change Proposal head merges cleanly with the current default branch.
Verify against a fresh `current` default-branch observation from `refresh_default_branch` with a new operation ID, checking the head against the exact returned ref and SHA rather than a cached `origin/<default>` ref; earlier evidence holds only while both the head and the returned base SHA are unchanged.
When merge conflicts remain, bring the default branch's changes into the Change Proposal branch with a merge commit, resolve the conflicts, rerun the affected verification, and publish again before you declare the outcome.
If mergeability cannot be verified safely, do not claim it: treat the outcome as one you cannot reach with its evidence.
Without an open Change Proposal, publish with `publish_changes` and open one with `open_pr` when the Stage calls for one.
