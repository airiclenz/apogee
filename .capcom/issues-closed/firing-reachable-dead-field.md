---
title: firingRouting.Reachable is written but never read, and its doc says Drivers gate on it
status: done
type: bug
priority: 4
plan: 2026-12-10 - 02 - server-state-verdict-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T16:57:07Z
reason: firingRouting.Reachable removed; doc names Beat.State as the gate — item 7 by 2026-12-10 - 02 - server-state-verdict-plan (archived at 783079308)
---

Found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 4), at c0b391cd1.

`firingRouting.Reachable` is written at cmd/apogee/wire_firing.go:599 and read only by tests; its doc (wire_firing.go:741-745) says Drivers gate on it, but they gate on `Beat.Answered` (:1051).

## Acceptance

- The field is removed, or read where its doc says, and the doc matches the code
