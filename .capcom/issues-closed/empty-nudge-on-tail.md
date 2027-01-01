---
title: "With stable-system-message on, runs give up after an empty reply: the retry nudge sits at the end of the tool result"
status: done
type: bug
priority: 1
created: 2026-12-30T12:10:47Z
closed: 2027-01-01T15:49:05Z
reason: "Fixed in 922614902, and the hosted and the local check of the fix both passed their registered rules. Owner's decision of 2027-01-01: stable-system-message stays on by default for local servers and off for hosted ones (adr-0072-amend-1230)."
---

With `stable-system-message` on, a run on Qwen4-35B-A3B often gives up after an empty reply (a reply of reasoning only: no text, no tool call), where the same run with the key off recovers. The key is on by default for local servers since `8d6d23a40`, which is not in a release yet.

## Evidence

apogee-sim measured the key hosted, on `qwen/qwen4-35b-a3b` at `darkbloom/int4`, task `workflow-dsl-engine`, 45 minutes, apogee `94d414fba`, against stock with the key off (Note `run-20261229-122253` there). It failed the rule registered for it:

| | Key on | Key off |
|---|---|---|
| Runs | 66 | 60 |
| Mean score | 0.320 | 0.684 |
| Ended on empty replies | 40 | 6 |
| Changed no file | 37 | 8 |

The difference is -0.364 (permutation test over runs, p = 0.00001; one-sided 95% lower bound -0.471, the bar was -0.20). An independent check derived the figures again and rescored the runs that changed files.

## Likely cause

After an empty reply the empty-response recovery sends the request again with a nudge. `injectCorrection` (`internal/agent/loop.go`) places it:

- **Key off:** the nudge goes into the system message (`Request.InjectContext`).
- **Key on:** it goes to the end of the last tool result, as an engine note (`Request.InjectContextOnTail`).

On the first such retry of each run, before any `task_list` call, the reply was empty again in **46 of 60 runs with the key and 15 of 47 without** (Fisher p = 0.000005). The task list is not the cause: 38 of the 40 runs that ended on empty replies with the key never called `task_list`.

This was found after the run and is not proven: no build has changed the nudge alone.

The key's gain does not need this placement. After a `task_list` call a median 0.885 of the previous prompt was still cached with the key, 0.087 without. On that first retry the cached share was about the same in both arms (median 0.22 and 0.21).

## Wanted

1. The nudge after an empty reply goes into the system message with the key on too, as it does with the key off. The task list stays where the key puts it. The cost is one re-read of the prompt per such retry, which stock has today.
2. Decide the same for the other text `injectCorrection` places under the key: other retry corrections and deferred corrections. They were not measured apart.
3. **The local check, before the next release.** The key passed locally on Qwen4-35B-A3B (`run-20261228-203511` in apogee-sim), but on five tasks where runs recover from empty replies, not on `workflow-dsl-engine`. On Muse Glimmer 1.5 that task does not provoke them. So the same harm is possible for local users. To test it: `workflow-dsl-engine` on local Qwen4-35B-A3B, stock (key on) against `apogee-stable-system-message-off`. If the fix is built first, measure the fixed build.

Until the check is done, a release would turn on by default a key that did clear harm in the largest run so far on a task that provokes empty replies. The alternative is to ship with the default off.

## Acceptance

- Tests show that with the key on the empty-reply nudge is in the system message of the retried request, that the next ordinary request has the unchanged system message again, and that the task list's placement is as before.
- What the other corrections do under the key is decided and written down, in an amendment to ADR 0072.
- The local check has run with a rule registered beforehand, and its result decides the default for local servers before the next release.
- The key stays off by default for hosted servers unless a hosted run with the fix passes.

## Links

- Notes `adr-0072-amend-1229` (the default) and `adr-0072-amend-1212` (the key); issue `system-message-cache-break` (closed).
- In apogee-sim: Notes `run-20261229-122253` and `arm-stable-system-message`, issue `stable-message-hosted`.

## Log

- 2026-12-30 Airic Lenz: Fix built: correctRetry puts an empty reply's nudge in the system message under the key too; deferred corrections stay on the tail (adr-0072-amend-1230). Open: the local workflow-dsl-engine check on the fixed build, which decides the local default before the next release.
- 2026-12-31 Airic Lenz: 2026-12-31 hosted check of the fix, measured in apogee-sim (Note run-20261231-111616, issue nudge-fix-hosted): passed its registered rule. qwen/qwen4-35b-a3b at darkbloom/int4, workflow-dsl-engine, 45 minutes, apogee 85fe79cda093, 28 runs per arm. Ended on empty replies: 5 with the key, 6 in stock with the key off (one-sided 95% upper bound of the difference 0.140, bar 0.30; before the fix 40 of 66 against 6 of 60). Mean score 0.757 against 0.663 (p = 0.36; before the fix 0.320 against 0.684). The cache gain stayed: a median 0.851 of the previous prompt cached after a task_list call, 0.067 in stock. So most of the harm is gone; up to about a quarter of it is not ruled out. The nudge as the cause is well supported, not proven: no run had both builds side by side. Hosted default: stays off; this run was too small for the rule set for turning it on (60 runs per arm). LEFT: the local workflow-dsl-engine check on Qwen4-35B-A3B, which decides the local default before the next release.
- 2027-01-01 Airic Lenz: 2027-01-01 local check of the fix, measured in apogee-sim (Note run-20261231-211258, issue nudge-fix-local): no gross harm seen, by the rule registered before the launch. Qwen4-35B-A3B on a local server, workflow-dsl-engine, 45 minutes, apogee 85fe79cda093, 6 runs per arm, all 12 valid. At the starter code's score: 1 of 6 with the key, 3 of 6 with it off. Mean score 0.549 against 0.481 (p = 0.61, so no gain shown). Cached after a task_list call: 0.99 or more of the previous prompt with the key, 0.06 to 0.34 without; waiting for first tokens 2.1 against 3.2 minutes per run. The run was small and could hardly have shown harm. The stronger evidence is a comparison against a scripted server: on the fixed build the requests are identical with the key on and off until the first task_list call, retries after empty replies included; on the build before the fix 3 of those 4 retries differ. Of the 40 hosted runs that gave up with the key before the fix, 38 had never called task_list. Not settled: whether an empty reply after a task_list call ends worse with the key; it happened once, and that run recovered (0.963).
