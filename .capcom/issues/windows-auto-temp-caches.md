---
title: "Windows Auto: pip, npm and cargo caches outside the box"
status: parked
type: feature
priority: 3
labels: [windows]
aliases: [apogee-m3p]
created: 2026-09-03T18:40:51Z
---

**Update 2026-12-09 — scope narrowed.** The box-local answer below was built for temp and the Go
cache. Every confined child now gets `TMPDIR`, `TMP`, `TEMP` and `GOTMPDIR` pointed at
`<scratch>/tmp`, `GOCACHE` at `<scratch>/go-build` and `XDG_CACHE_HOME` at `<scratch>/cache`
(`internal/subprocess/scratchenv.go`), and the session scratch dir is part of the box. Since v0.37.0
those three folders are created before the Windows label pass, so they get the Low mark too: a
confined `go build`, `go test` or anything that writes to `%TEMP%` works under the Windows fence.

**What is still open:** caches the redirect does not cover — pip's and npm's folders under
`%LOCALAPPDATA%` / `%APPDATA%`, `~/.cargo`, and any other toolchain cache with its own variable.
A confined `pip install`, `npm ci` or `cargo build` on Windows still fails at its first cache
write. `docs/manual/configuration.md` §Auto mode's blast radius states this limit and cites this
issue. Picking it up means deciding whether to extend the scratch redirect per toolchain
(`PIP_CACHE_DIR`, `npm_config_cache`, `CARGO_HOME`, …) or to give `ConfineWritablePaths` its first
writer; the original record below still frames that choice.

**Original record (2026-07-22), partly superseded by the update above:**

**Status:** recorded 2026-07-22 (Phase 5 review fixes,
`docs/plans/archived/2026-07-22 - 02 - phase5-review-fixes-plan.md` item 12). Not built by that
plan by decision — it needs its own design session. Sources: ADR 0020 §2 (the "Consequence for the
box builder" paragraph) and `docs/design/confinement-execution-contract.md` §7.

**The gap.** ADR 0020 §2 names the toolchain's cache/temp dirs a **hard prerequisite** on Windows,
not the ergonomic nicety contract §7 treats them as on Linux/macOS: the confined child runs under a
*low-integrity* token, and a Low process cannot write to an unlabelled (Medium) directory at all.
`%TEMP%`, `$GOCACHE`, `~/.npm`, `~/.cargo` and the pip cache all live outside the workspace and are
unlabelled, so under the Windows fence a confined `go build`, `go test`, `pip install` or `npm ci`
fails outright — not with a partial result, but at the first write to its cache or temp dir. The
workspace-scoped writes the fence does cover work fine; toolchain work under Auto does not.

**Why nothing bridges it today.** The box field that would carry those dirs,
`domain.Config.ConfineWritablePaths`, has only **readers** —
`internal/agent/dispatch.go:417` and `:457`, which copy it into
`domain.ConfinementBox.WritablePaths` for a tool call and for a hook-time subprocess respectively —
and, repo-wide, **no writer**: nothing probes for toolchain caches and nothing surfaces the field in
config, so it is always empty. Contract §7's own recommendation ("seed `WritablePaths` with the
detected toolchain cache + temp dirs by default, probed, not hard-coded") was never implemented on
any platform; on Windows it is the difference between a usable fence and an unusable one.
`internal/platform`'s `ScopeEnv` (the environment-scoping seam ADR 0020 §2 points at) exists and is
used by `git` and the Go toolchain, but `terminal` and `python_exec` inherit the user's `%TEMP%`
unchanged.

**The design question to settle when this is picked up:** a **box-local `%TEMP%`** — point the
confined child's `TMP`/`TEMP` (and `GOTMPDIR`, `GOCACHE`, …) at a labelled directory inside the box
via `ScopeEnv`, so nothing outside the workspace is ever marked — **versus labelling the user's own
cache/temp trees**, which is simpler but marks large, long-lived, shared trees Low (ADR 0020's own
"keep the labelled surface small" argument, and the ~1 ms-per-object walk cost, both cut against
it). ADR 0020 §2 already prefers the box-local answer, and calls it environment-scoped execution
plus box construction, **not** a `Confine` responsibility — so the work lands in the box builder and
the execution tools, and the `Confine` contract (§2) is unaffected. Whichever way it goes, it also
decides whether cache dirs are *probed* per toolchain or named in config, and it is the natural
moment to give `ConfineWritablePaths` its first writer.

## Log

- 2026-12-09 Airic Lenz: Scope narrowed: %TEMP% and GOCACHE now work under the Windows fence via the scratch redirect (v0.37.0); only pip, npm, cargo and other uncovered caches remain.
