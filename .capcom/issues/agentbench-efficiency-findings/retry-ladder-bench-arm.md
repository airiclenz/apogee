---
title: "apogee-sim bench arm: empty-retry-ladder and the widened recovery gate vs stock and Bypass (could flip the ladder on)"
status: open
type: task
priority: 1
created: 2026-12-15T09:55:28Z
---

The empty-reply recovery plan (`docs/plans/2026-12-15 - 00 - empty-reply-recovery-plan.md`) made
two changes to empty-response recovery and added one config key. Under the hard invariant the key
ships off (`docs/manual/configuration.md`, "The ship-off keys"; the precedent is ADR 0077's
`context-fill-notice`), and Bypass forces it off. An apogee-sim bench arm that measures it is what
could turn it on by default. This is apogee-sim work, not apogee.

What shipped:

- **Progress gate** (Floor guard, on for every model): past the first three assistant messages,
  recovery fires after a file write or at least two distinct tool calls of any tool, not only
  `read_file` reads of two paths. A model repeating one identical call still gets no recovery.
  Filed by `empty-recovery-terminal-reads`.
- **Fault clause** (on for every model): the empty-reply fault ends with whether recovery ran and
  how many retries it spent (`— empty-response recovery retried once`, `retried N times`, `had no
  retry left`, `did not fire`), so a trace tells a missed recovery from an exhausted one.
- **`empty-retry-ladder`** (ship-off key, default false): the first empty-reply retry sends the
  completion-check nudge as before. The second and third send a context-aware nudge instead: write
  the first file now with `write_file` when the conversation holds no file-mutating call and the
  tool menu offers `write_file`, otherwise make the next tool call now without planning again. Filed by `empty-recovery-gives-up`.

The benchmark is the one the parent issue describes (same server, model and pin). The key runs
against a stock arm and a Bypass run of the same build in the same bundle, so a gain or a loss can
be pinned on it. If it shows no loss against Bypass and halves the workflow-dsl-engine aborts, it
is proposed to the owner for a default-on flip; the flip itself is apogee work, decided on that
evidence.

## Acceptance

- `empty-retry-ladder` (from `empty-recovery-gives-up`): on a workflow-dsl-engine-only bundle on the same pin, with at least 26 runs per arm, the ladder arm aborts in at most half as many runs as a stock arm of the same build in the same bundle. (Runs 2 and 3 together: 20 aborts in 41 scored runs.)
- `empty-retry-ladder`: on the other four tasks, acceptance does not drop against Bypass.
- The widened progress gate (from `empty-recovery-terminal-reads`): on a bench re-run, no run faults on an empty reply without a recovery firing first; the fault clause tells the two cases apart.
- The result is recorded, and `empty-retry-ladder` is either proposed for a default-on flip with its evidence or recorded as staying off, with the reason.
