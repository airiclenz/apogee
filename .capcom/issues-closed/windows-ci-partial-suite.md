---
title: The Windows CI job runs only part of the suite
status: done
type: task
priority: 3
deps: [windows-full-suite-failures]
created: 2026-11-27T18:35:35Z
closed: 2026-12-02T07:46:15Z
reason: Windows job runs every package of go list ./...; first green full run 46736130696 in 18m06s, within the 60 min budget.
---

The `test-windows` job in `.github/workflows/ci.yml` runs eight package trees plus two tagged test
sets, not the suite; its comment calls the rest "Linux-shaped". The Oct 12 test-suite review
found Windows "flakes" were mostly real bugs, because nothing exercised Windows before a push.
Untagged tests in packages outside those eight trees compile on Windows (`GOOS=windows go vet`)
but never run there.

Wanted: run every package whose untagged tests are portable on the Windows runner, and mark the
Linux-only tests with a build tag or a `runtime.GOOS` skip that names why, so the job's package
list is "everything except what is tagged", not a hand-kept allow list.

## Why

A Windows defect found by CI on the same push is cheaper than one found as a flake a week later.

## Acceptance

- The Windows job runs all packages by default; a package or test left out says why in its own source.
- The job stays within the CI time budget (record the before/after run time in the log).
- No new fixed deadline is added to make a Windows test pass.

## Log

- 2026-11-30 Airic Lenz: Item 13 of docs/plans/2026-11-29 - 01 - guard-families-windows-ci-nolint-plan.md: the test-windows job now runs every package of go list ./... with -race (ConPTY trees -p 1, internal/tui, cmd/apogee and internal/session each in a step of their own, the rest from a derived list), timeout-minutes 60, no -run filters. Before: 2m07s for eight trees plus three -run sets (run 46291931697). After: record the first full run's time here. This issue closes after the first green full Windows run, by the owner.
- 2026-11-30 Airic Lenz: First full run: 39m35s (run 46445738998, job windows tests, 15:02:52-15:42:27Z; cmd/apogee alone 1836s) against timeout-minutes 60. Not green: 161 tests fail, tracked in windows-full-suite-failures.
- 2026-12-02 Airic Lenz: First green full Windows run: run 46736130696 (fbe5666b6), job windows tests 142960381320, 18m06s (20:18:05-20:36:11Z 2026-12-01) against timeout-minutes 60; before: 2m07s for the partial allow list (run 46291931697).
