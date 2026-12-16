---
title: The event stream does not say which text an empty-response recovery retry sent
status: done
type: task
priority: 3
plan: 2026-12-16 - 00 - first-write-nudge-plan.md
created: 2026-12-16T12:40:49Z
closed: 2026-12-16T14:40:25Z
reason: "Resolved by plan 2026-12-16 - 00 - first-write-nudge-plan (archived f6e8eafe8), item 3: reaction_fired for empty-response-recovery names the retry text in detail (nudge, ladder-write, ladder-act), tested and documented; the reasoning carry it named was removed by item 1."
---

When a Floor guard retries a Turn, the headless event stream records that it fired, but not what it
told the model. `reaction_fired` for `empty-response-recovery` carries the reaction, origin, moment
and action, and an empty `detail`. Empty-response recovery can send several different texts (the
completion-check nudge, two `empty-retry-ladder` lines, a reasoning carry), so a trace cannot show
which one a retry sent.

## Why

In the 2026-12-16 bench (apogee-sim `docs/diagnostics/2026-12-16 - agentbench-retry-ladder-run.md`)
the only way to tell whether the ladder line was sent was to infer it from prompt-token growth: 40 or
29 tokens, against 50 for the nudge. That is indirect, and it left 3 of the 32 ladder retries
unexplained.

## Acceptance

- `reaction_fired` for an empty-response recovery retry names which text was sent (an id is enough;
  the full text is not needed).
- A test covers the nudge, both ladder lines and the reasoning carry.
- The event's documentation describes the field.
