Before `publish_changes`, commit every intended change locally: it requires a clean committed workspace and preserves exact commit history, including merge commits.
Intermediate commits remain visible even if later commits remove their contents; do not rewrite published commits.
`open_pr` creates a new Pull Request; it does not edit an already bound PR.
