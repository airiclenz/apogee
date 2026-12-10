---
title: delegationWiring.noticeDebounce override is never set, so debounce()'s override branch is untested
status: open
type: task
priority: 4
labels: [testing]
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-10T16:39:19Z
---

Deferred out of the 2026-12-10 - 02 - server-state-verdict-plan run (item 6).

The plan-mandated `noticeDebounce` field on delegationWiring (cmd/apogee/delegation.go:190) is never set anywhere, unit tests included, so the override branch of `debounce()` (cmd/apogee/delegation.go:645-646) is untested; its doc comment ("A field so a test can shorten…", cmd/apogee/delegation.go:187-189) describes a use nothing makes. Item 6's run note claiming "only unit tests set it today" is wrong.

## Acceptance

- Either a test sets noticeDebounce and asserts the shortened notice debounce, or the field and branch are removed.
