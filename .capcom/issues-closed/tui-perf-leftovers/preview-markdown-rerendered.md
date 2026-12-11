---
title: The streaming preview is re-rendered as markdown from scratch on every batch
status: done
type: task
priority: 3
plan: 2026-12-11 - 00 - repaint-speed-plan
created: 2026-11-27T18:35:35Z
closed: 2026-12-11T14:14:09Z
reason: Streaming preview renders only changed markdown segments via a segment memo (items 10-11), frames pinned equal to a full repaint — repaint-speed-plan (2026-12-11 - 00), archived at 3eacfc626
---

Plan 08 item 6 cut a streamed batch to the preview tail, but within that tail `renderMarkdownBody`
runs cold each time (results doc §What stays open).

## Acceptance

- Appending to the preview renders only the changed tail of the markdown; the frame matches a cold render.
