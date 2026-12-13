---
title: README Privacy row omits default web search and Auto-mode network tools
status: done
type: task
priority: 2
labels: [privacy]
created: 2026-12-13T09:36:13Z
closed: 2026-12-13T09:39:49Z
reason: README Privacy row and offline FAQ now name the web tools, DuckDuckGo default, Auto-mode behaviour and remote-server transmission, and link PRIVACY.md
---

The Privacy row in `README.md:35` (and the FAQ around :306-309) says that on its own apogee only checks github.com for a release and runs a background `git fetch`, so turning those off means "no network request of its own". On a default install, though, the `web_search` tool sends queries to DuckDuckGo (`internal/tools/web_search.go:38-41`), and `web_fetch` / `http_request` reach URLs the model picks. They ask first in `ask-before` and `allow-edits` but run unasked in `auto` (`internal/agent/resolution.go:540-593`). The session-naming request (`auto-title`, on by default) also sends the first prompt to the configured server.

The wording is literally true (these are model-driven, not apogee's own) but reads narrower than the behaviour. `PRIVACY.md` (2026-12-13) states it in full; the README should agree with it and link to it.

## Why

The front door should not read as a stronger privacy promise than the privacy policy makes.

## Acceptance

- The README Privacy row and FAQ name the default web search provider and that network tools run unasked in Auto, and link `PRIVACY.md`.
