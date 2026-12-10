---
title: "Bare mktemp fails in a confined macOS call: the per-user temp dir is outside the box"
status: open
type: task
priority: 3
created: 2026-12-10T09:31:00Z
---

On macOS, bare `mktemp` and `mktemp -t` ignore `TMPDIR` and always write in the per-user temp dir (`/var/folders/<x>/T`, `DARWIN_USER_TEMP_DIR`). The scratch seed (contract §7, 2026-09-15) points `TMPDIR` into the box, so it does not help: a shell script that calls bare `mktemp` is denied in a confined call. Seen with VS Code's git askpass script (issue `sandbox-git-auth-hangs`).

## Why

Many scripts use bare `mktemp`. Making the per-user temp dir writable in the box is a small loosen of contract §7, but that dir is shared with other apps' temp files, so the owner decided (2026-12-10, while designing ADR 0113) to weigh it on its own, not inside the escalation design.

## Acceptance

- An owner decision: keep the dir outside the box (and say so in contract §7), or make it writable in the seatbelt box (with the reason recorded as a dated amendment).
- If writable: a confined `sh -c 'f=$(mktemp) && echo ok > "$f"'` succeeds on macOS, and the escape-probe harness still proves writes outside the box are blocked elsewhere.
