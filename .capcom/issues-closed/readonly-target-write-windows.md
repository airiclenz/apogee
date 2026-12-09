---
title: A write over a read-only file is refused on Windows only, naming the staging file
status: done
type: bug
priority: 3
created: 2026-11-30T15:46:15Z
closed: 2026-12-02T08:44:52Z
reason: "Policy: replace everywhere (owner, 2026-12-02). 1a3a08fc2: replaceName lifts the Windows read-only attribute for the replace; replaceError names the caller's path. Pinned by TestSafeWriteFile_ReplacesAReadOnlyTarget, TestFenceCopyFile_ReplacesAReadOnlyDestination, TestFenceRename_ReplacesAReadOnlyDestination and TestSafeWriteFile_FailedRenameRemovesStagingFile; Windows CI run 46841605815 ok for internal/security."
---

Every writer through the fence (`security.Fence.WriteFile`, internal/security/fence.go) stages a `.apogee-tmp-*` file and renames it over the target. On Linux the rename replaces a read-only target (0o444, even 0o000) because it needs only write access to the directory. On Windows, Go's `Root.Rename` does not pass `FILE_RENAME_IGNORE_READONLY_ATTRIBUTE`, so a target with the read-only attribute is refused with a raw `renameat .apogee-tmp-<hex> f.txt: Access is denied.` (seen in CI run 46445738998, TestWriteFile_Execute_WritesThroughAnUnreadableOriginal). Not a regression: the older direct write failed on a read-only file on both platforms; the Linux side changed when the staged write arrived.

## Why

The same write behaves differently per platform, and the Windows message names an internal file the model cannot act on.

## Acceptance

- One policy for read-only targets on every platform (refuse in plain words, or replace them), decided and pinned by a test
- A refusal names the target, not the staging file
