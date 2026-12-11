---
title: Moving the block cursor repaints an unchanged transcript
status: done
type: task
priority: 3
plan: 2026-12-10 - 05 - output-redaction-and-repaint-plan.md
created: 2026-11-27T18:35:35Z
closed: 2026-12-11T07:24:10Z
reason: "Resolved by output-redaction-and-repaint-plan (archived 7a8a00403) item 7: parkAt repaints only on a stale paint; TestCursorMoveDoesNotRepaintTheTranscript and TestPanelJumpDoesNotRepaintTheTranscript pin the cache untouched."
---

Moving the block cursor, or jumping from the side panel, repaints a transcript whose content did
not change (results doc §What stays open: "park without repainting").

## Acceptance

- A cursor move or panel jump repaints only the rows whose marker changed; a test pins that the transcript cache is not rebuilt.
