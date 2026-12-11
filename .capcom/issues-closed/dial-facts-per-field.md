---
title: "An entry's dial facts are separate fields in four engine carriers (architecture review 2026-12-10 #3)"
status: done
type: task
priority: 3
labels: [architecture]
plan: 2026-12-11 - 00 - architecture-review-1210-cleanup-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T23:06:50Z
reason: "Pursued as a plan: items 6-10 add domain.Dial embedded in Config, UpstreamSpec, DelegationTarget and upstreamBinding; resolved by plan 2026-12-11 - 00 - architecture-review-1210-cleanup-plan (archived at b9d90620e)"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 3), read at c0b391cd1, not built or run.

Endpoint, key, wire, request-extra and api-prefix are spelled as separate fields in four engine carriers: `domain.Config` (internal/domain/config.go:23-121), `UpstreamSpec` (internal/agent/rebind.go:278-316), `DelegationTarget` (internal/agent/delegationtarget.go:46-73) and `serverBinding` (internal/agent/serverbinding.go:32-46), and they are copied field by field in three serverBinding projections (:80-101, :179-189, :221-229) and in the host (cmd/apogee/dial.go:94-207). Only `dialOptions` (internal/agent/construct.go:648-656) reads them. `request-extra` (5e41fe152) and `api-prefix` (838cf9d0c) edited the identical engine files the same way; a new dial key costs about 13 code files.

The review proposes one plain dial-facts value, carried whole by each carrier, read only by `dialOptions` and embedded in `upstreamBinding`; serverBinding keeps its absent-versus-zero rule for the ranked half. Outside ADR 0083 part 4 (its engine half is not covered), so no amendment. Touches ADR 0031: `apogee.Config`, `UpstreamSpec` and `DelegationTarget` are public aliases, so Driver composite literals change. Keeps ADR 0010 and ADR 0078 D7.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
