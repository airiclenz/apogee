---
title: The fail-fast preamble stops lines that capture an exit status, such as cmd; echo $?
status: done
type: task
priority: 2
created: 2026-12-12T12:14:35Z
closed: 2026-12-12T15:24:46Z
reason: "Resolved by item 7 of the bench-efficiency plan (docs/plans/archived/2026-12-12 - 00 - bench-efficiency-plan.md, archived at 98f86f2fa): a fail-fast stop on a line that reads $? now carries a capture note showing cmd || ec=$?, and every fail-fast note names || ec=$?; the preamble is unchanged, so ADR 0056 holds as is."
---

The terminal tool runs every POSIX script under a fail-fast preamble (`set -e`, ADR 0056), so a
line stops at the first command that fails. Models commonly write exit-status idioms that expect
the line to go on: `cmd; echo "exit=$?"`, `out=$(cmd); ec=$?`, `cmd || true; next`. Under
`set -e` the line stops at `cmd` and the `echo` never runs. The model then spends a turn working out
why its own status capture did not print.

## Evidence

In the run described below:
- 112 terminal calls were stopped early by the preamble. 45 of them were lines chained with `;`
  where the model clearly expected every command to run.
- At least 12 of those, in 10 runs, broke a `$?` capture outright.
- `cli-with-subcommands` (all three repetitions): `node todo/main.js bogus; echo "exit=$?"`. The
  model wanted the exit status of an unknown subcommand and got a fail-fast stop.
- `storage-promise-migration` repetition 0 lost turns 6 and 7 this way. Turn 7's reasoning: "is
  the command substitution inside an assignment causing fail-fast?". It fixed the line in turn 8
  with `|| ec=$?`.

The note apogee adds (`failFastExitNote`, `internal/tools/terminal.go:412`) explains fail-fast but
does not say how to capture an exit status. pi, Claude Code and opencode run shell commands without
`set -e`.

## Code

- `internal/platform/host.go:605` onwards: `failFastPreamble`.
- `internal/tools/terminal.go:412`: `failFastExitNote`.
- ADR 0056 (`capcom know show adr-0056`) owns the fail-fast decision. A change to the preamble
  itself is a decision for that record; a change to the note is a wording change.

## Directions seen so far (not prescriptions)

- Make the note name the idiom: when the stopped line goes on to read `$?`, say that fail-fast
  stopped it, and show `cmd || ec=$?` or a separate call.
- Or detect a `$?` read directly after a failed command and run that line without fail-fast.
- Or leave the preamble alone and say it in the tool description.

## How this was found

A head-to-head benchmark of four coding agents on one local model. Each agent ran stock and
headless in a fresh Linux container per run: apogee v0.38.1 (commit `c0b391cd1`) as
`apogee headless --format json --mode auto --no-save`, confined (bubblewrap), with only the web
tools disabled and the session-title call off; pi 0.79.8; Claude Code 2.1.341; opencode 1.19.6.
All four talked to the same server: Splash on an Apple-silicon Mac serving Qwen4-35B-A3B
(35B MoE, about 3B active, a reasoning model, UD-IQ4_XS quantisation, 196,608-token context,
default reasoning effort medium). A logging proxy between the agents and the server recorded
every request's latency and token counts and stripped sampling parameters, so the server's
defaults applied to every agent alike.

There were 32 tasks × 3 repetitions per agent (380 of 384 runs completed; one task's third
repetition was cut short). Each task is a small seeded repository in Go, JavaScript or Python with
a written request: fix bugs, refactor, migrate an API, or implement a module from a numbered
specification. Runs had a 45-minute wall limit. When an agent finished, a hidden acceptance test
suite it never saw scored the workspace as the fraction of checks passed. Mean acceptance over
95 paired runs: Claude Code 0.982, apogee 0.978, pi 0.954, opencode 0.889. 27 of the 32 tasks
were solved fully by every agent; the differences sit on five hard tasks.

The evidence below comes from apogee's JSONL event stream (`usage`, `reaction_fired`,
`stream_reset`, `tool_call`, `tool_result` events) and the proxy's per-request records. v0.39.0
changes none of the code named here.

## Acceptance

- A terminal call whose line captures an exit status (`cmd; echo $?`, `x=$(cmd); ec=$?`) either
  runs as the model meant, or comes back with a note that names the capture and how to write it
  under fail-fast. Driven tests cover both forms.
- ADR 0056's fail-fast guarantees for ordinary multi-command lines still hold, and if the decision
  changes, the record carries an amendment.
