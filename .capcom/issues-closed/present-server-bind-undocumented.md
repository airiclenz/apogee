---
title: User docs do not say the SSH document server listens on every interface
status: done
type: task
priority: 3
labels: [security, privacy]
created: 2026-12-13T09:36:13Z
closed: 2026-12-13T09:39:49Z
reason: docs/manual/configuration.md now states the all-interfaces bind, the per-link protection and the firewall advice; no bind setting added
---

Over SSH, `present_document` starts a document server with `net.Listen("tcp", ":"+port)` (`internal/present/server.go:321`): it listens on every interface, not loopback. That is deliberate (the comment above `startLocked` and ADR 0019: each document is served at a random capability-token URL, connections are capped and every stage is timed out), because the viewing browser is on another machine.

The user docs (`docs/manual/configuration.md` §document server, around :3490) call it a "small built-in server" but never say it is reachable by anyone who can route to the box, nor how to keep it to loopback (for example via port forwarding) if they want that. Found while writing `PRIVACY.md` (2026-12-13).

## Why

A user on a shared or public network should be able to see that a document is reachable by link from that network, and decide.

## Acceptance

- The configuration reference states the bind address, the token protection and the lifetime, and how to restrict it (or an owner decision to add a bind setting).
- `PRIVACY.md` section 3 still matches.
