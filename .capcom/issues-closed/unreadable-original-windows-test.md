---
title: TestWriteFile_Execute_WritesThroughAnUnreadableOriginal has no Windows skip
status: done
type: bug
priority: 2
deps: [windows-full-suite-failures]
created: 2026-11-30T08:33:55Z
closed: 2026-12-02T07:41:25Z
reason: Skip landed in 0051e9080; Windows CI run 46736130696 (job 142960381320) reports ok github.com/airiclenz/apogee/internal/tools.
---

Deferred from plan docs/plans/2026-11-29 - 01 - guard-families-windows-ci-nolint-plan.md (item 10b). internal/tools/write_file_test.go:183 TestWriteFile_Execute_WritesThroughAnUnreadableOriginal writes a mode-0o000 file and is gated only by `os.Geteuid() == 0` (line 186), which is never true on Windows. NTFS has no POSIX mode bits (0o000 only sets the read-only attribute), so the test has no Windows skip and may fail on the first full Windows CI run now that item 13 runs every package, `internal/tools` included, on the Windows runner.

## Acceptance

- The test skips on Windows with a `windows: …` reason, or is proven to pass there, and the Windows CI job is green for internal/tools

## Log

- 2026-11-30 Airic Lenz: Windows skip added (uncommitted). Linux PASS; GOOS=windows vet + test -c clean. Windows CI SKIP unverified until a push. The "green for internal/tools" clause also needs windows-full-suite-failures (12 other internal/tools tests fail there).
- 2026-11-30 Airic Lenz: Skip landed in 0051e9080; Windows CI run 46486972199 no longer fails the test. Open only for the "green for internal/tools" clause, which waits on windows-full-suite-failures.
