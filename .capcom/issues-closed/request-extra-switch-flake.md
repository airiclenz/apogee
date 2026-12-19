---
title: TestE2ERequestExtraFollowsAServerSwitch sends before the server switch connects and fails now and then
status: done
type: bug
priority: 3
created: 2026-12-19T14:37:55Z
closed: 2026-12-19T16:42:07Z
reason: "The test waits for the connected: note. With the model probe slowed by one second the old wait failed 6 of 6 and the new one passed 10 of 10; -race -count=50 passes."
---

`TestE2ERequestExtraFollowsAServerSwitch/target_names_none` (cmd/apogee/request_extra_test.go) fails now and then under `-race`, also on unchanged code (seen at 709f615b1 on 2026-12-19 while verifying other work). By the verifier's reading, the test sends its prompt before the server switch has connected.

## Why

A test that fails without a defect hides real failures. `make check` was green twice the same day, so it is rare.

## Acceptance

- The cause is confirmed, and the test waits on the connected switch instead of on time.
- With the stub server's model probe slowed by one second, the old wait fails and the new one passes (50 plain runs pass on the old wait too, so they prove nothing alone).
- 50 runs with `-race -count=50` pass.

## Log

- 2026-12-19 Airic Lenz: Cause confirmed: the test waited for the target's model name, which the notice "sub-agents: routing to grunt-box (seat-target-model)" already shows, so the prompt could go out before the move bound a model ("cannot send — still connecting"). With the model probe slowed by one second (throwaway change) the old wait failed 6 of 6 and the new one, on the "connected:" note, passed 10 of 10. The fix passes -race -count=50 and is in the working tree, uncommitted. No other test in cmd/apogee waits on a model name with this hole.
