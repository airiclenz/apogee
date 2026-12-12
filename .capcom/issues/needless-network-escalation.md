---
title: The model escalates curl and other network-only commands out of the sandbox, though the network is open inside it
status: open
type: bug
priority: 2
deps: [network-escalation-bench-arm]
plan: 2026-12-12 - 01 - builtin-git-fetch-and-network-wording-plan.md
created: 2026-12-12T14:12:55Z
---

In Auto with workspace confinement on, the model escalates plain network commands (`curl`
against a public site) to `unconfined: true`. The network is already open inside the box
(ADR 0012), so each escalation is an approval prompt the user never needed to see.

Seen with a mid-size local model (2026-12-12): after a deploy, the model checked the live site four times with `curl -s https://…`,
each sent with `unconfined: true` and a justification such as "Checking the live website to
confirm the new manual page is published." It never tried a sandboxed call first. All four
prompted the user. Session approval memory keys on the command, so each new `curl` line asked
again.

Cause, likely: the `unconfined` description in `internal/tools/terminal.go`
(`terminalEscalationProperties`) says the flag is "for a command that needs what the box
withholds (a git push or fetch with your credentials, a CLI login)" but never says what the box
does **not** withhold. A model reading "sandbox" assumes no network. The confinement-denial
labels name the escalation route, but this model escalated before any denial.

Option: say in the `unconfined` description that the network is open inside the box, and that
only writes outside the workspace and credential/login access need escalation. Keep the
`git push` / `git fetch` / CLI-login examples so legitimate escalations still happen. Check the
wording against every backend: the description is published only where the backend can fence
the filesystem, but network-deny backends (landlock ABI ≥ 4, bwrap with a network namespace)
must not be told the network is open if a configuration denies it.

This text is model-facing and published for every model, Bypass included (ADR 0113 decision 3).
ADR 0113 rejected shipping the arguments off until bench evidence, because confined Auto cannot
push without them. A wording change has a bare loop to regress (the current wording), so measure
it: the risk is a model that stops escalating `git push` and fails on the credential denial instead.

## Acceptance

- The `unconfined` description (or another model-facing text the escalation path already uses) tells the model the network is open inside the box, wherever that holds for the session's backend
- A drift or unit test pins the wording to the backend's network claim, so a network-deny box is never described as open
- A bench comparison (apogee-sim) against the current wording shows fewer escalations of network-only commands and no drop in legitimate `git push`/`fetch` escalations

## Log

- 2026-12-12 Airic Lenz: The unconfined wording shipped in "fix(tools): say the network is open inside the box in the unconfined description" (plan 2026-12-12 - 01, item 8). The bench comparison this issue's Acceptance asks for is filed as network-escalation-bench-arm; this issue depends on it and stays open until the arm reports.
