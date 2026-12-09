---
title: make lint accepts a bare //nolint:forbidigo with no reason
status: done
type: bug
priority: 3
plan: 2026-11-29 - 01 - guard-families-windows-ci-nolint-plan.md
created: 2026-11-29T17:29:17Z
closed: 2026-11-30T08:49:51Z
reason: "Resolved by plan 2026-11-29 - 01 - guard-families-windows-ci-nolint-plan item 1 (archived at 1dcc83730): nolintlint enabled with require-specific and require-explanation, every existing directive passes make lint."
---

The unbounded-read rule added to `make lint` (`.golangci.yml:10-11`, forbidigo) lets a call through when it carries `//nolint:forbidigo // <why the source is bounded>`. The reason is required by convention only: `nolintlint` is not enabled in `.golangci.yml`, so a bare `//nolint:forbidigo` with no reason passes the lint just the same. Found closing out the bounded-reads-and-fuzzing plan (item 7).

## Why

The reason is the reviewable record of why a read is bounded; without enforcement a new unbounded read can be silenced with no justification.

## Acceptance

- `make lint` fails on a `//nolint:forbidigo` that carries no reason (e.g. `nolintlint` with `require-specific: true` and `require-explanation: true`, scoped so existing directives pass or are given reasons)
- Every existing `//nolint` directive in the tree passes the new check
