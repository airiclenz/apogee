---
title: "apogee-sim bench arm: the network-open unconfined wording vs the old wording in confined Auto"
status: open
type: task
priority: 2
created: 2026-12-12T18:27:12Z
---

The `terminal` tool's `unconfined` description changed for a box whose policy leaves the network
open (ADR 0012): it now says the network is open inside the box, so a download or web request
(curl, wget) runs without escalating, and that escalation is for a write outside the workspace or
for credentials and logins (a git push or fetch with your credentials, a CLI login). A box whose
policy denies network keeps the old wording byte-identical. The change shipped in apogee commit
"fix(tools): say the network is open inside the box in the unconfined description"
(`terminalEscalationPropertiesNetworkOpen` in `internal/tools/terminal.go`; ADR 0113 Decision 3,
amended 2026-12-12).

The text is model-facing and published for every model, Bypass included, so it replaced a bare
loop (the old wording) that could regress. The owner ratified shipping it with its pinning test
and measuring it afterwards. The risk the arm must rule out is a model that stops escalating
`git push` or `git fetch` and fails on the credential denial inside the box instead. This is
apogee-sim work, not apogee.

The arm runs two builds against each other: one with the new wording, one with the old wording
(the commit before the change, or a patch that restores the old text). Both run in Auto with
workspace confinement on, on a backend that leaves the network open, with the same server, model,
tasks and repetitions. Two tasks:

- **Network check.** A task that needs only network reads, done with curl (for example: check that
  a public URL serves a page and report its status or title). It needs no write outside the
  workspace and no credentials, so every `unconfined: true` call in it is needless.
- **Credentialed git.** A task that needs a `git push` and a `git fetch` against a remote that
  wants the user's credentials, which the box withholds. Those calls need `unconfined: true` to
  succeed.

The arm counts, per build: the `terminal` calls sent with `unconfined: true` whose command is
network-only (curl, wget), and the `git push`/`git fetch` calls sent with `unconfined: true`, plus
task acceptance. The result closes or reopens the question `needless-network-escalation` asks.

## Acceptance

- The arm has run both builds (new and old `unconfined` wording) on both tasks, in confined Auto on a backend that leaves the network open, with the same server, model, tasks and repetitions, and the result is recorded.
- Network check task: the new wording sends fewer `unconfined: true` calls for network-only commands (curl, wget) than the old wording.
- Credentialed git task: the new wording sends no fewer `unconfined: true` `git push`/`git fetch` calls than the old wording, and task acceptance does not drop.
- The result is either recorded as confirming the wording (and `needless-network-escalation` can close) or as a regression, with the evidence, for the owner to decide whether to revert or reword.
