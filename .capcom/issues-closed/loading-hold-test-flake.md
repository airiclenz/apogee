---
title: TestE2ELoadingServerHoldsSend can fail on a probe landing between the loading stub's Close and the new Serve
status: done
type: bug
priority: 3
labels: [flaky-test]
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-10T16:39:18Z
closed: 2026-12-10T21:58:16Z
reason: "Item 2 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): stubllm holds a discovery reply until a named gate is released, so TestE2ELoadingServerHoldsSend uses one stub with no close-then-serve gap."
---

Deferred out of the 2026-12-10 - 02 - server-state-verdict-plan run (item 5).

TestE2ELoadingServerHoldsSend (cmd/apogee/e2e_offline_recovery_test.go:111) has a small flake window: a beat already in flight at Enter earns an immediate follow-up probe that can land between `loading.Close()` (cmd/apogee/e2e_offline_recovery_test.go:151) and the replacement `stubllm.Serve` (cmd/apogee/e2e_offline_recovery_test.go:152). That probe finds no server, the held send is refused, and the test then fails loudly on `server offline` (cmd/apogee/e2e_offline_recovery_test.go:166). It never passes falsely.

## Acceptance

- The test cannot observe a gap between the loading stub and the up stub (or waits out an in-flight probe before swapping), and passes repeatedly under APOGEE_TEST_SLOW=1.
