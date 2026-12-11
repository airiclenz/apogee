---
title: Paint the footer's "confined" word in the success tone
status: done
type: task
priority: 3
labels: [tui]
created: 2026-12-10T15:02:15Z
closed: 2026-12-11T20:33:59Z
reason: "Resolved by plan tail-paint-bg-launch-footer-tone-plan (item 1), archived at a78c3a7bc: the confined word renders in footerSuccess under every scheme, unconfined stays error-toned, gated keeps the mode colour, marker cells unchanged and pinned by tests."
---

In Auto, the footer's mode marker carries a second word about Auto's blast radius (`confinementWord`, internal/tui/model.go:4892): "confined", "unconfined" or "gated". Today "unconfined" is split off and painted in the error tone (`m.th.errorFg`, model.go:4411-4414), while "confined" and "gated" ride the mode's own colour inside the marker's single Render (the comment at model.go:4400-4406 explains why).

Wanted (owner, 2026-12-10): "confined" is painted in the colour scheme's `success` role, the ok-green the footer already uses for its git counts (`footerSuccess`, internal/tui/theme.go:427, :730), split off the same way "unconfined" is, so its ` · ` separator travels with the word and the painted text still re-joins to exactly the layout's mode text (`footerModeText`, the string the pointer addresses). "unconfined" stays in the error tone, unchanged. "gated" is not part of this request and keeps the mode's colour.

## Why

The footer should show at a glance that Auto is fenced: green for confined, red for unconfined.

## Acceptance

- In Auto with confinement on and a backend that fences writes, the footer's "confined" word (with its separator) renders in the scheme's success colour on the footer's field, in every colour scheme
- "unconfined" still renders in the error tone, and "gated" in the mode's colour
- The mode marker's click and hover cells are unchanged (the split re-joins to `footerModeText`); a test pins the colours and the cells
- The comments at model.go:4400-4406 and on `confinementWord` describe the new tones
