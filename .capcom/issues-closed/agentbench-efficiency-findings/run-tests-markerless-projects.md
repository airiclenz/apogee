---
title: run_tests refuses markerless JS and Python test setups, costing a turn each
status: done
type: task
priority: 2
created: 2026-12-11T05:15:52Z
closed: 2026-12-12T15:24:47Z
reason: "Resolved by items 8 and 9 of the bench-efficiency plan (docs/plans/archived/2026-12-12 - 00 - bench-efficiency-plan.md, archived at 98f86f2fa): run_tests now runs markerless JavaScript tests with node --test and markerless Python tests with pytest else python -m unittest, and its refusal suggests a concrete terminal command."
---

On the first benchmark run (the parent issue describes the setup), 22 of apogee's 55 `run_tests` calls returned `no test runner detected`. Those
were JavaScript tasks run as `node <test>.js` with no `package.json` test script, and Python
tasks with tests but no pytest config. The refusal already says to use `terminal`, so each one
cost a turn and the model then ran the command there. Pi has no such tool and ran tests through
`bash` straight away.

Options to weigh once there is evidence: detect more runners (`node --test`, test files named
`*test*.js`, `python -m unittest` discovery); make the refusal include a suggested command; or
leave `run_tests` out of the tool list when the workspace has no marker. The last is a
tool-surface change that should be measured, not assumed.

## Run 2 evidence (2026-12-12)

Confirmed on the second benchmark run (the parent issue describes the setup): 26 of apogee's 65
`run_tests` calls, in 25 runs, returned `no test runner detected in the workspace root… Use
terminal`. About 21 of them were the only call in their turn, so each cost a whole turn. Every run
recovered by running the tests through `terminal`. The setups were JavaScript projects tested with
`node --test` or `node test/*.js` without a `package.json` test script, and Python tests without a
pytest configuration. Code: `internal/tools/run_tests.go`. Detecting `node --test`, `test/*.js` and
`python -m unittest` discovery is low risk.

Opened on 2026-12-12: confirmed in two runs.
