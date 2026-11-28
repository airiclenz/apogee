---
title: The Exchange-close undo capture has a fixed 2-minute deadline
status: done
type: task
priority: 4
labels: [slow-box]
plan: 2026-11-28 - 00 - audit-bounds-guards-deadlines-plan.md
created: 2026-11-27T21:27:15Z
closed: 2026-11-28T21:21:06Z
reason: "Resolved by plan 2026-11-28 - 00 - audit-bounds-guards-deadlines-plan (item 9), archived at d36633d8e: in-Step undo capture ends only by the store backstop or Step cancel; a failed capture is reported to the user with its cause."
---

`internal/agent/agent.go:1664`: the undo capture at Exchange close has a fixed 2-minute cap; on
expiry it degrades to funnel-only coverage. A verifier noted that this fence overrides the store's
30-minute backstop. On a throttled box with a large repo a healthy run silently loses undo coverage.

Fix: wait on the capture with a backstop sized for the slowest hardware (consistent with the store's
own backstop), and surface the degradation when it happens. See `toolchain-probe-fixed-deadline`
for the shared decision.

Source: `docs/reviews/code-audit-2026-11-27.md` (Medium, independently verified).

## Acceptance

- A slow but progressing capture completes; degradation, when it happens, is visible to the user.
