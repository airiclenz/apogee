---
title: "The transcript paint keeps no index of which rows each block drew (architecture review 2026-12-10 #8)"
status: done
type: task
priority: 3
labels: [architecture, tui]
plan: 2026-12-10 - 05 - output-redaction-and-repaint-plan.md
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T07:24:10Z
reason: "Resolved by output-redaction-and-repaint-plan (archived 7a8a00403) items 9-10: decided and pursued; a block-to-row index beside the painted lines and an incremental re-lay of only the blocks whose key moved (TestFoldToggleLaysOnlyTheToggledBlock)."
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 8), read at c0b391cd1, not built or run.

The per-block paint cache is deep, but its result reaches the frame through one O(N) walk: `renderedTranscript` (internal/tui/render.go:42) is flat parallel slices with no block-to-row map, so any frame-key change other than a pure preview append walks every block (a live star's blink, a toggle, a cursor-driven repaint). `splicedPaint` (internal/tui/model.go:3430-3436) is the one hand-built exception, guarded by six conditions and limited to the tail. One cause behind `live-star-repaints-transcript`, `repaint-linear-in-session` and `repaint-small-leaves`.

The review proposes keeping a block-to-row-range index beside the painted lines and re-laying only blocks whose key moved, plus the separator joins on their edges; `splicedPaint` becomes one use of it. Hard parts: `railJoin` depends on both neighbours, `transcript.place` inserts mid-list (ADR 0039), run-view rooting changes the whole paint. Touches the paint-cache contract and ADR 0040's "relayout plus full repaint" consequence (`repaint-linear-in-session` already says an amendment comes first). Keeps ADR 0011.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
