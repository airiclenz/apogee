---
title: Escalation trust guard misses a cmd move word spelled through variable expansion
status: done
type: bug
priority: 3
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-10T18:45:52Z
closed: 2026-12-10T21:58:16Z
reason: "Item 7 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): the cmd reading counts an expanded command word before git as a move; table rows in cmdline_git_test.go and guard rows in escalationguard_test.go."
---

On Windows, the escalation trust guard (ADR 0113 decision 8) reads an escalated `terminal` line the way cmd reads it. It refuses a line that moves before git runs (`cd sub & git push`), since the trust read covers only the call's `workdir` and inherited `GIT_DIR`. But a move word hidden by variable expansion is not seen as a move: `c%PATH:~0,0%d sub & git push` or `%X% sub & git push` (with `X=cd`). Such a line gets the trust read at the `workdir` instead of the moves refusal, so the repository git actually pushes from is never read.

The same line read the same way before item 8 (the POSIX reading does not see it as a move either), so this is a gap in the new cmd reading, not a regression.

## Why

Plan `2026-12-10 - 03 - git-trust-guard-plan` item 8 taught the guard to read a cmd line on Windows. It counts git spelled through a substring expansion as git (`internal/security/cmdline_git.go:93`, `hasCmdSubstringExpansion`), but its move check (`cmdWordsMove`, `internal/security/cmdline_git.go:102`, and `cmdWordIsDirectoryBuiltin`, `:122`) never asks the same question of a move word. A line that hides its `cd` the same way it may hide git therefore escapes the moves refusal.

## Acceptance

- On a cmd terminal, `security.CmdLineRunsGit` reports elsewhere for `c%PATH:~0,0%d sub & git push` and `%X% sub & git push`, and the escalation trust guard refuses such a line with the moves note
- A table row for each in `internal/security/cmdline_git_test.go` and a guard row in `internal/agent/escalationguard_test.go`
