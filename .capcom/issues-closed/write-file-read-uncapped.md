---
title: write_file loads an existing file with no size cap
status: done
type: task
priority: 2
plan: 2026-11-28 - 00 - audit-bounds-guards-deadlines-plan.md
created: 2026-11-27T21:27:15Z
closed: 2026-11-28T21:21:05Z
reason: "Resolved by plan 2026-11-28 - 00 - audit-bounds-guards-deadlines-plan (item 3), archived at d36633d8e: write_file reads at most 64 MiB of an existing file and the result says no undo copy was kept."
---

`internal/tools/write_file.go:118`, `internal/tools/write_target.go:148-149`: `write_file` reads the
existing file with uncapped `target.read()`, once for diff regions and again for the undo
pre-image. Sibling edit tools use `readCapped`.

Overwriting a multi-GB file on an 8 GB box loads it into memory up to twice.

Fix: bound the regions pre-read with `readCapped` (fall back to `okInsertedRegion`); cap or skip the
journal pre-image above a size limit with an explicit "not undoable" note.

Source: `docs/reviews/code-audit-2026-11-27.md` (Medium, independently verified).

## Acceptance

- Overwriting a file over the cap reads at most the cap, and the result says the write is not undoable; a test pins it.
