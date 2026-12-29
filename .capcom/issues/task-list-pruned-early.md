---
title: Pruning removes the task list's result, and small prompt re-reads come back
status: open
type: task
priority: 3
created: 2026-12-29T08:59:15Z
---

With `stable-system-message` on (the default on a local server), the model reads its task list in the
result of its last `task_list` call, and each request simply extends the one before, so a server's
prompt cache keeps working. Pruning takes the oldest tool results first and makes no exception for that
result. On a long run or in a small context window the first prune that reaches it stubs it. apogee then
sends the list at the end of every request, and the server reads the stretch from there on again each
time, until the model calls `task_list` again.

No bench run so far was long enough to show how often this happens (largest prompt 76,619 tokens).

Sparing the held list from pruning would remove these re-reads. It costs no extra tokens, since the list
is sent either way, but in a long conversation the model would then not get the list repeated near the
end. Not decided: this is the owner's choice. Background: `adr-0072-amend-1227` ("What remains") and the
closed issue `system-message-cache-break`.

## Acceptance

- The owner has decided whether pruning spares the newest `task_list` result.
- If it does: a test shows that after a prune the result still shows the list, no note is added at the
  tail, and each request extends the one before. If it does not: the decision is recorded in ADR 0072.
