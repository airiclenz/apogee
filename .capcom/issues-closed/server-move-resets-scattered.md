---
title: "What survives a server move is written three ways in the TUI heartbeat state (architecture review 2026-12-10 #6)"
status: done
type: task
priority: 3
labels: [architecture, tui]
plan: 2026-12-11 - 00 - architecture-review-1210-cleanup-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T23:06:50Z
reason: "Pursued as a plan: items 11-12 route every server move through one heartbeat leave transition and take the fallback's state; resolved by plan 2026-12-11 - 00 - architecture-review-1210-cleanup-plan (archived at b9d90620e)"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 6), read at c0b391cd1, not built or run.

Three sites reset per-server heartbeat state on a server move, each differently: the `/server` switch resets everything (internal/tui/heartbeat.go:851), `followFallback` resets a hand-picked subset and keeps the left server's failure count, failure text, model list and effort support (:906-915), and `foldServerBind` resets only the send-pending fields (internal/tui/prebound.go:186). The field doc lists the three sites by hand (heartbeat.go:42-49). Each new per-server field has had to visit all three (c5351553d for sendPending/sendDraft/sendDue; `lastRebindFailed`, adr-0024-amend-1111).

The review proposes that heartbeatState own one "leave this server" transition, parameterised by the kind of move. Whether followFallback should keep the old server's model list is an owner call the transition would make visible. Keeps ADR 0011 and ADR 0024 (amendments 1111, 1205).

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
