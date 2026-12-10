---
title: A remembered /model pick may come back as an external config edit
status: done
type: bug
priority: 3
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-01T06:11:25Z
closed: 2026-12-10T21:58:16Z
reason: "Item 3 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): driven tests pin a remembered /model pick and a Launch profile load as no external edit; the key-migration writes stay pinned by TestKeyOfferAnswersAreNotExternalEdits."
---

Unconfirmed: found by reading code in the 2026-12-01 architecture review (docs/reviews/architecture-review-2026-12-01.html, card 2); not reproduced.

With `remember-model` on (the default), a `/model` pick writes `model:` onto the session's `servers:` entry (`recordModelChoice`, cmd/apogee/wire_verbs.go:274), and a Launch profile load writes `launch-profile:` the same way (`recordLaunchProfile`, :306). Neither re-takes the config watcher's baseline (`externalEdit.refresh`, cmd/apogee/settingsedit.go:330), and `servers` is not in the never-report list (`reloadNeverReports`, :299). The watcher's diff compares the whole `servers` list (`settingChanged`, :378), so the write should be seen as a change: the transcript would say "config changed on disk — applied: servers", the `/settings` row would be marked as edited outside, and the servers reload would run.

The same holds for the two key-migration writes `SaveServerKeyCommand` (cmd/apogee/keymigrate.go:356) and `SaveServerPlaintextKeyOK` (:317).

The same class of bug was fixed for `/sub-agents-server` by a per-key exemption (archived plan `2026-08-31 - 03`).

## Why

ADR 0041 decision 8: a write apogee itself makes must not come back as an edit. A note about a change the user did not make in the file is noise, and the reload it triggers is work nobody asked for.

## Acceptance

- A driven test picks a model with `remember-model` on and asserts the transcript carries no "config changed on disk" note and the `servers` row no external-edit mark
- The same holds for a Launch profile load and the two key-migration writes
- If the test shows the note does not appear today, close this with the reason
