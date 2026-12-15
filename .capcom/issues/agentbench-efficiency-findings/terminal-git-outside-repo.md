---
title: Outside a git repository the model runs git through the terminal instead, so git-tools-need-repo moves the failures rather than removing them
status: open
type: task
priority: 3
created: 2026-12-15T07:59:39Z
---

With `git-tools-need-repo: true`, a session whose workspace is not a git repository is offered no
git tools. The session decides this once, before its first request
(`internal/agent/treesnapshot.go:194`), and the menu leaves the git family out
(`internal/agent/loop.go:2425`). On the bench that part works. But the model then types `git` into
`terminal`, gets `fatal: not a git repository`, and loses the turn anyway. Failing git commands per
run do not drop.

The closed `git-tools-without-repo` listed two options: leave the git tools off the menu, or say
in the prompt that the workspace is not a repository. Only the first was built. Nothing tells the
model the workspace is not a repository. The host orientation block
(`internal/agent/prompts/orientation.txt`, rendered by `orientationBlock` at
`internal/agent/orientation.go:153`) states the workspace, scratch dir and other harness facts, but
not this one, though the session already knows the answer.

## Evidence

Two apogee-sim Agent bench runs on OpenRouter `qwen/qwen4-35b-a3b` pinned to Darkbloom int4. The
bench workspaces are never git repositories. Five tasks × five reps per arm.

**What the key does:**

| | git-tools-need-repo | other arms |
|---|---|---|
| Tool menu at turn 0 (`context_cost`) | 20,026 bytes, 5,019–5,038 tokens | 24,284 bytes, 6,119–6,144 tokens |
| First request's prompt, median (Run 3) | 6,112 tokens | 7,253–7,255 tokens |
| Native `git_*` calls that failed, both runs | 0 in 50 runs | 12 in 175 runs |

The menu is 17.5 % smaller, about 1,100 prompt tokens on every request.

**What it does not do.** Tool results containing "not a git repository" (each run's last attempt):

| Run | | git-tools-need-repo | apogee | Bypass | retry-carries-reasoning | stable-system-message |
|---|---|---|---|---|---|---|
| Run 3 | terminal | 7 | 4 | 4 | 7 | 5 |
| Run 3 | native | 0 | 1 | 2 | 0 | 1 |
| Run 2 | terminal | 4 | 4 | — | 3 | 2 |
| Run 2 | native | 0 | 4 | — | 1 | 3 |

Over both runs the key's arm has 11 failing git commands in 50 runs (0.22 per run). The other arms
have 41 in 175 runs (0.23 per run).

- **Each one costs a turn.** In 43 of the 52 failures the git command was the only call of its
  turn (10 of 11 in the key's arm). A turn is a full request; in Run 3 the key's arm had a median
  prompt of 35,716 tokens per request.
- **What the model runs:** `git status` and `git diff` to see what it changed, `git stash` to run
  the tests against the original code and pop its changes back, and `git log`. Examples from the
  key's arm in Run 3:
  - `cd /work && git status --short 2>&1 | head -3 && git stash -q 2>&1 && python3 -m unittest …`
  - `cd /work && go build ./... && go vet ./... && go test ./... && git status --short && git diff --stat | tail -5`
  - `cd /work && git status 2>&1 | head -3; node --version`

The efficiency-keys-bench-arm Acceptance for this key reads "no git tool call in a non-repository
workspace fails with `not a git repository`". That holds for the native tools only.

## Why it matters

The key's gain is small, and terminal git takes back part of it: about 0.2 wasted turns per run,
each a full request. Some of these commands are baseline checks (`git stash`, run the tests, pop)
that fail before the tests run. Stock apogee
offers the git tools and also gets failures from them (12 native failures in 175 runs), so telling
the model would help without the key too.

## How this was found

apogee-sim Agent bench, hosted mode, 45-minute limit, hidden acceptance suites:

- **Run 2** (2026-12-13), apogee v0.39.0 (`574818f78`): bundle
  `openrouter-darkbloom-int4-qwen4-35b-a3b-20261213-213250`.
- **Run 3** (2026-12-14/15), apogee v0.40.0 (`1c726e1d1`): bundle
  `openrouter-darkbloom-int4-qwen4-35b-a3b-20261214-135839`, with a `bypass: true` arm.

Counts are from the traces (`tool_call` and `tool_result` events). Write-up: apogee-sim
`docs/diagnostics/2026-12-15 - agentbench-run-3.md`, "git-tools-need-repo".

## Acceptance

- A session whose workspace is not a git repository tells the model so, or answers a terminal
  `git` command in a way that does not cost a turn. A test pins it.
- On a bench re-run of the same five tasks × five reps (non-repository workspaces), the changed
  arm has at most 0.05 failing git commands per run, native and terminal together, against 0.22
  and 0.23 above.
- Acceptance does not drop against Bypass in that bundle.
