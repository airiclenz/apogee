---
title: Deleting a session leaves its prompts in the stored prompt history
status: open
type: task
priority: 3
created: 2026-12-19T16:42:07Z
---

Deleting a session, or letting the retention sweep remove it, leaves its prompts in the workspace's file under `~/.apogee/prompts/`. They go only when the file is trimmed or deleted by hand.

## Why

Someone who deletes a session may expect its prompts to go with it. The off switch `prompt-recall: false` stops new writes and cleans up nothing. Stored prompts carry no session id, so this needs a design first (`prompt-recall-undocumented`, 2026-12-19).

## Acceptance

- An owner decision on whether deleting a session and the retention sweep remove that session's prompts; built and tested if yes.
- `PRIVACY.md` and `docs/manual/sessions.md` match the result.
