When creating PRs, target my fork by default, not the upstream project, unless told specifically.

When working in a new PR, always update the `CHANGELIST` section in `README.md` to record the changes and include a link to the PR.

## Upstream Syncs

- When merging changes from upstream, ignore upstream `README.md` entirely. Keep this fork's README, including its `CHANGELIST` section; do not merge or copy upstream README changes.
- Upstream workflows may target the `master` branch. This fork renamed `master` to `main`, so adapt workflow branch references from `master` to `main` when bringing them over. Workflows in this fork should target `main`.
