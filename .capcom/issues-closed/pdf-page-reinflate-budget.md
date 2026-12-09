---
title: Per-page re-inflation of a shared content stream breaks the single PDF budget
status: done
type: task
priority: 1
plan: 2026-11-27 - 00 - pdf-parser-hardening-plan.md
created: 2026-11-27T21:27:15Z
closed: 2026-11-28T13:14:14Z
reason: "resolved by pdf-parser-hardening-plan (archived 2c5176ead), item 8: nesting verdict memoised per content stream"
---

`internal/doctext/pdf.go:1852-1881`: `pageContentNesting` calls `readPDFSyntax` with a fresh 64 MiB
inflate limit per page, and `GetPlainText` inflates the same stream again, while the preflight
charges a shared `/Contents` stream once.

2000 pages sharing one large content stream cost minutes of CPU for one `read_file`. Cancellation
still ends it.

Fix: cache the nesting verdict per content-stream object number, or pass a shared remaining-inflate
budget.

Source: `docs/reviews/code-audit-2026-11-27.md` (Medium, independently verified).

## Acceptance

- A shared content stream is inflated for the nesting check at most once per document; a test pins it.
