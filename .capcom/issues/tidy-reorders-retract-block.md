---
title: go mod tidy always rewrites the retract block's order
status: open
type: bug
priority: 3
created: 2026-12-11T09:04:48Z
---

`go mod tidy` always rewrites go.mod's `retract ( … )` block from the ascending order the repo keeps (`v1.1.0`, `v1.7.0`, `v1.8.0`, `v1.8.1`) to newest first (`v1.8.1` … `v1.1.0`). `go mod tidy -diff` exits 1 on clean `main` for that alone, under go1.26.11 and go1.26.12 alike (found 2026-12-11 during the x/net v0.64.0 bump, f62363d4a).

Why it matters:
- Every dependency bump must put the block back by hand, or the commit carries an unrelated reorder of a block AGENTS.md says to keep "exactly as it is".
- A `go mod tidy -diff` gate (none exists today in `make check` or CI) would fail on clean `main`.

The order is not load-bearing for the release tool: `checkRetractKept` (cmd/release/version.go) compares the sorted sets. But `retractBlock` (same file) renders the block ascending and its comment says that is "as the repository's own go.mod carries it", so a change of order touches that text too.

## Acceptance

- `go mod tidy -diff` exits 0 on clean `main`
- The retract block still names exactly the versions `update.RetractedVersions` lists, and `checkRetractKept` still passes
- `retractBlock`'s rendering and comment match the order go.mod carries
