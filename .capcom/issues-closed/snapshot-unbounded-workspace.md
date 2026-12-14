---
title: Undo snapshot hashes the whole workspace with no size limit, so the first write-capable call seems to hang
status: done
type: bug
priority: 1
plan: 2026-12-14 - 01 - snapshot-size-bound-and-footer-server-click-plan.md
created: 2026-12-14T08:19:08Z
closed: 2026-12-14T10:33:21Z
reason: "Resolved by plan 2026-12-14 - 01 - snapshot-size-bound-and-footer-server-click-plan (archived d1db15d7c): files over 64 MiB left out of the snapshot and named, slow capture announced as a snapshot, cancel stops cleanly, temp packs swept, docs and ADR 0074 amended."
---

Seen 2026-12-14 in a workspace of about 116 GB of model weight files (several of 20 GB), not a git repository. The first tool call of a session was a harmless `terminal` command, and it did not start for minutes.

**Cause.** Before the first write-capable call of an Exchange, `dispatch.go` calls `journal.MarkPre`, which captures the whole workspace with `git add -A` into the store under `~/.apogee/snapshots/` (`internal/snapshot/store.go`, `stageAndWrite`). Nothing bounds the size of a file or of the workspace; only `workTreeBackstop` (30 min) ends the run. The capture is synchronous, so the tool call waits for it.

**Effect.**
- The call looks hung. After 4 minutes git was still on the first large file, with 8 GB written. Whether the TUI shows that a snapshot is running was not checked.
- The store can fill the home disk: model weights barely compress, and there was about as much to copy as the disk had free.
- A capture that is cancelled or killed leaves `objects/pack/tmp_pack_*` files. Three interrupted captures left about 28 GB. `gcSnapshotDirs` (`cmd/apogee/wire.go`) removes a store only by age or when its session has no record, so this stays on disk.
- A new session in the same workspace pays it all again.

**Workaround.** A `.gitignore` in the workspace listing the large files; the capture honours it.

`snapshot-git-fixed-deadline` raised the old 60 s deadline so a large workspace on a slow box can finish. A size limit must not turn that back into a time limit.

## Acceptance

- In a workspace with files far larger than source code, the first write-capable call starts without copying them into the snapshot store, and the user is told which paths undo does not cover.
- A capture that takes long is visible to the user as a snapshot, not as a hung tool call, and `esc` ends it.
- An interrupted capture leaves no `tmp_pack_*` file behind after the next capture or cleanup.
- A large source tree on a slow disk still gets a full snapshot.
