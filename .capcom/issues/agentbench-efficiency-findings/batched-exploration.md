---
title: Exploration takes one item per call over several turns where pi batches it in one
status: parked
type: task
priority: 2
created: 2026-12-11T05:15:52Z
---

apogee explores a fresh workspace one item per call, usually over 2–3 turns, for example
`list_dir` → `find_files` → `read_file(go.mod)` → `list_dir(pkg)`. Pi does the same in one
call (`ls /work; cat go.mod; ls pkg`). Across all 72 runs apogee made 244 read/list/find/grep
calls to pi's 74 `read` calls (pi also reads through `bash`). The biggest per-task gaps in
requests per run: `topo-sort-deterministic` 11.6 vs 5.6, `multi-file-refactor` 10.3 vs 5,
`concurrent-task-scheduler` 10 vs 5, `money-cents-refactor` 14.3 vs 8.

Related: apogee sometimes iterates many turns on a self-written throwaway test.
`concurrent-task-scheduler` rep 0 took 17 turns, about 12 of them editing and re-running a
scratch test, where pi wrote one check and ran it once. Run 2 checked whether that verification buys correctness: see the child
`verification-depth-hard-tasks`.

Options: encourage parallel reads in the opening turn (apogee already issues parallel calls
sometimes); a one-shot workspace overview; prompt guidance to batch exploration.

## Run 2 evidence (2026-12-12)

Confirmed but small on the second benchmark run (the parent issue describes the setup):
- pi read several files in one shell call (`for f in …; do cat "$f"; done`) 55 times on the easy
  tasks; apogee did so 3 times.
- Turns before the first write: easy tasks 1.7 (pi) against 2.2 (apogee); hard tasks 4.4 against
  6.9.
- Calls per turn were the same (1.24 against 1.27, with 20% of turns making several calls), so
  apogee does batch: it batches tool calls, not reads inside one call.
- With the other small items this is about 80 turns, roughly the 10% easy-task gap.

**Parked:** small payoff. Pull forward only when the owner decides to.
