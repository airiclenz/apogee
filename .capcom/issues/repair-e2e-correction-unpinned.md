---
title: "TestE2EReactionIdentity/repair cannot pin the tool-call-repair correction: stubllm matches only the last message"
status: open
type: task
priority: 3
created: 2026-12-14T08:09:35Z
---

Deferred from plan '2026-12-14 - 00 - unanswered-tool-calls-400-plan.md' (follow-up fix F1, commit d24bd0e4f).

stubllm cannot match a turn on a non-last request message (`when:` reads only `last_message` and the system messages: `internal/stubllm/script.go:341`, `internal/stubllm/match.go:40`), so `cmd/apogee/testdata/stubllm/identity-repair.yaml:25` picks its retry turn by order and the `TestE2EReactionIdentity/repair` e2e (`cmd/apogee/e2e_reactionidentity_test.go:115`) cannot pin that a before-the-opening tool-call-repair correction is present. The unit tests `TestRetryExchange_RepairRetryAnswersEveryToolCall` and `TestFloorGuard_ToolCallRepairRetriesUnderBypass` (internal/agent) still do. A stubllm matcher on any request message would restore the e2e check.

## Why

The repair e2e no longer fails if the correction goes missing from the retried request.

## Acceptance

- A stubllm `when:` matcher can match a turn on any request message, not only the last one
- identity-repair.yaml's retry turn matches on the tool-call-repair correction, so TestE2EReactionIdentity/repair fails when the correction is absent
