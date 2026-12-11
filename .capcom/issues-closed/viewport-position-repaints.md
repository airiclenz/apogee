---
title: "Positioning the transcript view goes through a full repaint (architecture review 2026-12-10 #4)"
status: done
type: task
priority: 3
labels: [architecture, tui]
plan: 2026-12-11 - 00 - repaint-speed-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T14:14:09Z
reason: Closed as not worth the reading-position refactor (ratified design call); item 1 folded refreshViewportAnchored into parkAt — repaint-speed-plan (2026-12-11 - 00), archived at 3eacfc626
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 4; the 2026-12-01 review's "where the reader stands" note, promoted on grown evidence), read at c0b391cd1, not built or run.

Moving the view onto a line repaints even when no paint input changed: `refreshViewportAnchored` (internal/tui/model.go:3583) runs a full `refreshViewport` and then `SetYOffset`; `followBlockCursor` (internal/tui/blockcursor.go:347-366) calls it twice. At HEAD `m.detached` has 12 writers in 6 files, there are 8 viewport-offset writes in 3 files and 8 repaint-to-position calls (refreshViewportAnchored ×5, runview.go:303-358, sidepanel.go:1528-1537), and doc.go:1391-1412 lists five named exceptions to "arm mutates; tail repaints". `cursor-move-repaints` is the direct symptom.

The review proposes one stated reading position (an anchor, or "follow the tail") set as a request by any handler and landed once by the Update tail (`settle`) after whatever repaint the frame key demands, or with none. Keeps ADR 0011 and the tail order. Independent of `transcript-paint-unindexed`.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
