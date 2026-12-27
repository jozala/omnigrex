# Documentation of current behavior only

## Goal

Describe Omnigrex as it works today, for readers who have never seen an earlier version.
Remove references to removed behavior, earlier releases, and one-time migrations, and make the user-facing pages easy to scan and to find.
Mariusz approved this plan and its answers on 2026-12-27.

## Approved answers

1. Delete the original implementation plan, the OpenCode migration, the dogfooding page, the redirect pages, and the plans that no decision record links to.
   Keep the plans that decision records cite, and unlink them from current guides.
   In decision records, fix links and rename the "Omnigrex 2.0" headings to "Later changes", and keep the rationale.
2. In contributor documentation, remove history and correct errors, without restructuring it.
3. Keep the installation instructions, and delete the cutover and version-specific upgrade instructions.
4. Change the code that exists only for earlier versions, in a pull request of its own.
   The documentation test that requires the former metric names, and the comments of the shipped Workflow Definitions, change with the documentation.
5. Render Mermaid diagrams on the website, bundled with the site and without an external CDN.
6. Shorten `project-concept.md` to a vision that matches the current model, and show Mariusz the draft before it is final.
7. Public page addresses may change without redirects.
8. A release is coming soon, so the installation guide is written for it.

`docs/plans/first-iteration.md` stays unchanged.
The name is written "Omnigrex".

## Steps

1. **History and errors.** Remove historical text in every page in scope, delete the obsolete pages, and correct statements that contradict the code.
2. **Reference.** Split `docs/reference/repository-configuration.md` into focused pages, move UI behavior to the user guide, and move agent-internal contracts to the contributor guides.
3. **Owner and operator guides.** Split the milestone, observability, and retention guides, and organize troubleshooting by symptom.
4. **Gaps and diagrams.** Add a template chooser, a list of the Workflow Definition members, a guide to writing a Workflow, a table of Human Handoff causes, instructions to start an installation over, and diagrams.

Step 1 is one pull request, step 2 another, and steps 3 and 4 a third.
The code of answer 4 is a fourth.

## Verification

Check each rewritten statement against the code, the schemas, and the shipped Definitions.
Run `mise run docs-check`, `mise run docs-site-check`, and `mise run check` for every pull request, and the integration tests that execute documented commands when their pages change.
