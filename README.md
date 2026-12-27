This is a fork of [yuzi-co/btproxy](https://github.com/yuzi-co/btproxy); see [upstream/README.md](https://github.com/yuzi-co/btproxy/blob/main/README.md).

## CHANGELIST

Changes in this fork are tracked in [PR #1](https://github.com/fopina/btproxy/pull/1), the [upstream v0.10.0 sync in PR #5](https://github.com/fopina/btproxy/pull/5), [PR #7](https://github.com/fopina/btproxy/pull/7), and [PR #8](https://github.com/fopina/btproxy/pull/8).

- Updated the CI push trigger to follow the `main` branch.
- Removed OpenWrt and Linux package builds and signed repository publishing from releases; future tags publish static binary archives and Docker images only.
- Dropped Windows from CI and binary releases.
- Added a scheduled and manually triggered workflow to open PRs for new stable upstream releases.
- Removed MIPS builds; CI and binary releases now target Linux amd64 and ARM only.
- Updated the README flag-table check to skip when this fork delegates documentation to upstream.
- Synced upstream changes through v0.10.0.
- Updated the Go toolchain to 1.27.5 to pick up standard-library vulnerability fixes.
