---
title: ADR 0114 context
---

Until this record, every exec tool resolved its optional `workdir` with `resolveWorkdirInRoot`
(`internal/tools/exec_common.go`), that is `security.ResolveInRoot` against the workspace root, on
every call, whether or not the call ran inside the confinement box. Three defects came from that one
check:

- **The guard's remedy was refused** (issue `escalated-git-sibling-repo`). In confined Auto an
  escalated `terminal` call (ADR 0113) that ran git after a `cd` into a sibling repository was
  refused by the trust guard (`security.RunsGitElsewhere`) with a note to set `workdir` instead. With
  `workdir: ../sibling` the guard's own resolution (`escalationWorkdir`,
  `internal/agent/escalationguard.go`) failed with `ErrPathEscape`, and the guard refused again
  because the config "could not be read". The config was never unsafe; it was never read. The model
  went in a circle and gave up. Under ADR 0101 decision 1 a remedy apogee announces that a guard then
  refuses is a regression.
- **An approval that cannot change the outcome** (issue `approval-ignored-workdir-escape`). A call
  with an out-of-root `workdir` was shown in the Approval pane first, and only after the user's yes
  refused by the tool. The check is static and cheap; it can run before the gate.
- **A fence a `cd` walks around** (issue `workdir-fenced-confine-off`). After `/confine off`, with
  `confine-to-workspace: false`, or on an approved ask-before call, nothing else is fenced and a `cd`
  in the command reaches any directory, yet `workdir` stayed fenced and its refusal named no remedy.
  The model read it as "this directory is forbidden" and stopped, just after the user removed the
  fence to let it work there.

So the fence on `workdir` added friction where the call is unfenced and did nothing a `cd` could not
undo; it matters only where the box itself holds the call to the workspace.
