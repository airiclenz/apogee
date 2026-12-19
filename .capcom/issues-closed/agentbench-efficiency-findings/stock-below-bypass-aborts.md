---
title: Stock apogee aborts more often than Bypass on workflow-dsl-engine
status: done
type: bug
priority: 2
created: 2026-12-18T17:05:49Z
closed: 2026-12-19T13:30:23Z
reason: "Not a defect. 'Stock differs from Bypass only in the model-shaping classes that are on by default' is wrong: at the four run commits bypass: true gates only keys that ship off and advise/shape Reactions, none of them armed, so both arms were the same agent (glossary Note bypass-mode). The gap (22 of 52 against 11 of 53, p = 0.021; 23 of 57 against 14 of 58, p = 0.074 with the third run) is most likely chance. Evidence: docs/reviews/retrospective-2026-12-19.md, section 7a."
---

In both workflow-dsl-engine bundles on OpenRouter `qwen/qwen4-35b-a3b` (Darkbloom int4),
stock apogee aborted more often than apogee under Bypass: 11 of 26 against 6 of 26
(2026-12-16) and 11 of 26 against 5 of 27 (2026-12-17); pooled 22 of 52 against 11 of 53,
Fisher p = 0.021. Mean acceptance on 2026-12-17 was 0.426 against 0.632.

apogee's hard invariant is that nothing it puts in front of a model may make it perform worse
than the bare loop, and Bypass is that bare loop. Stock differs from Bypass only in the
model-shaping classes that are on by default. If the gap is real, one of them costs runs on
this task. It also weakens every bench gate worded "at most half of stock's aborts": a key
that merely brings stock up to Bypass's level passes it two times in three.

Cause unknown. `hard-task-arms-bundle` runs 40 stock and 40 Bypass runs on this task with one
build and reports them as its noise line; that is the next data point.

## Acceptance

- The stock-against-Bypass abort counts of `hard-task-arms-bundle` are recorded here.
- If the gap holds (pooled p below 0.05 over all three bundles' stock and Bypass runs): what
  stock sends that Bypass does not is listed for this task from the request records, and the
  behaviour responsible is named and either fixed, switched to ship-off, or given its own
  issue. If the gap does not hold, this issue is closed as noise with the figures.
