---
title: Prompt history is undocumented, cannot be turned off, and outlives session deletion
status: done
type: bug
priority: 2
labels: [privacy]
created: 2026-12-13T09:36:13Z
closed: 2026-12-19T16:42:07Z
reason: "prompt-recall: false switches the stored prompts off, and PRIVACY.md and the sessions page describe them. Deleting prompts together with their session was left for later by the owner: prompt-recall-session-delete."
---

apogee keeps every typed prompt for up-arrow recall in `~/.apogee/prompts/<sha256-8hex>.jsonl`, one file per workspace, with the workspace path and a timestamp (`internal/recall/store.go:21-51`). It keeps the newest 1000 per workspace and rewrites the file once it passes 2000 lines.

Three gaps, found while writing `PRIVACY.md` for the winget submission (2026-12-13):

- No user doc mentions it: not `docs/manual/sessions.md`, `docs/manual/configuration.md`, `README.md` nor `SECURITY.md`. `PRIVACY.md` is the only place that names it.
- There is no setting to turn it off, unlike `server-stats`, `undo-snapshots` and `auto-title`.
- Deleting a session (`^d` in `/sessions`) removes the record, journal and undo store but leaves that session's prompts in recall, and `sessions.max-age` / `sessions.max-count` do not touch it either.

## Why

A user who deletes a session, or sets a retention limit, reasonably expects its prompts to go too; prompts can hold pasted secrets. The privacy policy now has to describe a store the manual does not.

## Acceptance

- The manual (sessions.md and the configuration reference) documents the recall store: path, contents, cap.
- An owner decision on a setting to turn recall off, and on whether session deletion and the retention sweep prune recall; implemented and tested if yes.
- `PRIVACY.md` section 2 and 5 still match the code.

## Log

- 2026-12-13 Airic Lenz: Documented in docs/manual/sessions.md (Prompt history section) and PRIVACY.md. Open: the owner decision on an off switch and on pruning recall with session deletion / the retention sweep.
- 2026-12-19 Airic Lenz: Owner's decision, 2026-12-19: add a setting that turns prompt history off. Pruning it together with a session is left for later: a stored prompt carries no session id (internal/recall/store.go, record), so old prompts cannot be matched.
- 2026-12-19 Airic Lenz: Landed (uncommitted): new key prompt-recall (default true, global-only, live in /settings). Off, ~/.apogee/prompts/ is neither written nor read and no file is deleted; up-arrow still recalls the running session's prompts from memory. A gate in cmd/apogee/promptrecall.go sits in front of the store. Documented in configuration.md, sessions.md, PRIVACY.md sections 2 and 5, the starter config.yaml, layout.md, the prompt-recall glossary Note and CHANGELOG. Named after the glossary term, which rules out 'prompt history'. Pruning with session deletion stays open by the owner's decision.
