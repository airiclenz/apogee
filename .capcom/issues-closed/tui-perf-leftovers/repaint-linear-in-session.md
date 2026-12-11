---
title: Repaints stay linear in session length
status: done
type: task
priority: 3
created: 2026-11-27T18:35:35Z
closed: 2026-12-11T20:33:59Z
reason: "Resolved by plan tail-paint-bg-launch-footer-tone-plan (items 5-12), archived at a78c3a7bc: a cold repaint following the tail draws only the visible tail (first frame 5.3 ms vs 104 ms at N=900, numbers logged); head walks stay linear per the owner's ratified closing criterion."
---

An all-hit repaint is ~7.6 ms and a cold repaint ~111 ms at 900 blocks (results doc §What stays
open). Lazy, visible-first painting is the structural remedy; plan 08 kept it out by design.
Needs design work (likely an ADR amendment to the paint cache) before a plan.

## Acceptance

- A cold repaint costs in proportion to the visible rows, not the session length; golden frames and the nil-cache equality tests still pass.

## Log

- 2026-12-10 Airic Lenz: Architecture review 2026-12-10 card 8 proposes the shared cause behind this, live-star-repaints-transcript and repaint-small-leaves: tracked as transcript-paint-unindexed.
- 2026-12-11 Airic Lenz: Re-measured at the close of docs/plans/2026-12-11 - 00 - repaint-speed-plan.md (Pi 5, no -race): BenchmarkPerfAuditBlocks at N=900 — repaint (all-hit) 4.76 ms/op (4763449 ns, 1655584 B, 8273 allocs), resize (cold re-lay) 104.4 ms/op (104388377 ns, 14224510 B, 198693 allocs); view 1.41 ms/op. The cold repaint is still linear in session length: lazy, visible-first painting stayed out of that plan and still needs its own design.
- 2026-12-11 Airic Lenz: Measured at the close of docs/plans/2026-12-11 - 01 - tail-paint-bg-launch-footer-tone-plan.md (Pi 5, no -race, tail paint on): BenchmarkPerfAuditBlocks at N=900 — view 1.39 ms/op; repaint (all-hit) 4.70-4.90 ms/op (1.66 MB, 8273 allocs); resize (cold repaint following the tail, first frame) 5.27-5.40 ms/op (2.28 MB, 10438 allocs), down from 104.4 ms with the full paint (re-measured with the switch off: 104-106 ms); resize+drain (the resize plus all 150 drain messages, one Update and View each, to the full paint) 352-361 ms/op (60 MB, 955k allocs) — 137-139 ms of that is the drain's Updates, the rest the 150 Views at ~1.4 ms; resume (fresh resumed model, first WindowSizeMsg and View) 51-53 ms/op (14.3 MB). The first frame now costs in proportion to the visible rows (3.5 ms at N=48, 4.0 ms at N=300, 5.3 ms at N=900; the head walk stays linear, accepted); the total work to the full paint is larger than the old one-shot cold paint, spread over the drain's Updates.
