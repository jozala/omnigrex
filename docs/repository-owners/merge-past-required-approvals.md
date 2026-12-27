# Merge past required approvals

[Repository-owner guide](README.md) · [Deliver a milestone](deliver-a-milestone.md)

The slices' merge Stage and the milestone's publish Stages merge with the Developer App.
On a default branch that requires approving reviews, GitHub refuses those merges unless the Developer App may bypass that requirement, and each refused merge moves its Work Item to Human Handoff.
Omnigrex does not count on GitHub for the review there: the merge Stage merges only the head that the correctness Reviewer approved, and a Side Pull Request carries only the plan text that Omnigrex holds.
The bypass is an accepted risk: an orchestrator bug, or anyone who holds the Developer App's private key, could merge an unreviewed pull request into that branch, as they already can on a branch that requires no approving review.

Omnigrex recommends this narrow setup and does not enforce it.
Doctor reports a missing bypass as a notice, for each rule that requires approving reviews that the Developer App cannot bypass, or when it cannot read whether the Developer App can, and accepts any bypass that lets the Developer App merge.

The recommended setup splits the default branch's rules into two rulesets:

- one that holds only the approval requirement, with the Developer App on its bypass list in the bypass mode "For pull requests only", the API's `bypass_mode: pull_request`;
- one that holds the required status checks and the other branch rules, with no bypass.

A ruleset's bypass list covers the whole ruleset, so the Developer App can then merge a pull request past the approvals, but it can never push to the branch directly, since a direct push is no pull request, and never skip the required checks of the other ruleset.

## Create the approval ruleset

1. In the repository on GitHub, open **Settings**, then **Rules**, then **Rulesets**.
2. Click **New ruleset**, then **New branch ruleset**.
3. Name it, such as `default branch: approving reviews`, and set **Enforcement status** to **Active**.
4. Under **Bypass list**, click **Add bypass**, select the Developer App among the apps, and click **Add selected**.
   The App appears in the list only while it is installed on the repository.
5. In the Developer App's row of the bypass list, change **Always allow** to **For pull requests only**.
6. Under **Target branches**, click **Add target**, then **Include default branch**.
7. Under **Branch rules**, select **Require a pull request before merging**, and clear every other rule that is selected, such as **Restrict deletions** and **Block force pushes**, which the other ruleset holds.
8. Under **Require a pull request before merging**, set **Required approvals** to the number of approving reviews you require, and keep any other pull request options you use, such as code owner review.
9. Click **Create**.

## Create the checks ruleset

1. Click **New ruleset**, then **New branch ruleset** again.
2. Name it, such as `default branch: checks`, and set **Enforcement status** to **Active**.
3. Leave **Bypass list** empty.
4. Under **Target branches**, click **Add target**, then **Include default branch**.
5. Under **Branch rules**, select **Restrict deletions**, **Block force pushes**, and **Require status checks to pass**.
6. Under **Require status checks to pass**, click **Add checks** and add each check that must pass before a merge.
   Select **Require branches to be up to date before merging** only if you want it: the merge Stage then sends a slice that is behind back to its Developer, and a Side Pull Request of the milestone that falls behind moves the milestone to Human Handoff: close the Side Pull Request, or merge it yourself, then add `omnigrex:run` to the milestone Issue to resume.
7. Click **Create**.

Then move any approval requirement out of other rulesets and classic branch protection, since a rule that the Developer App cannot bypass still refuses its merges, and run doctor: it reports no missing bypass once the Developer App can bypass every rule that requires approving reviews.
For classic branch protection instead of rulesets, add the Developer App to the apps allowed to bypass required pull requests, as the [merge Stage reference](../reference/merge-stage.md) describes; that bypass also lets it push directly.
