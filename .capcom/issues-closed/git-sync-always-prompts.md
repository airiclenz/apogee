---
title: git fetch and git pull ask for approval every time they need the user's login or a sibling repository
status: done
type: task
priority: 2
related: [needless-network-escalation]
plan: 2026-12-12 - 01 - builtin-git-fetch-and-network-wording-plan.md
created: 2026-12-12T14:16:05Z
closed: 2026-12-12T19:09:30Z
reason: "Resolved by 2026-12-12 - 01 - builtin-git-fetch-and-network-wording-plan (archived at 89fa91769): built-in git fetch Allow rule (ADR 0115 limits it to fetch, all Drivers), transcript line, /settings row, builtin-allow-rules opt-out, manual and glossary updated; git pull and push keep asking."
---

`git fetch` and `git pull` are routine in a coding agent, but apogee asks for approval every
time they need to run outside Auto's confinement. In Ask-before and Allow-edits they ask too, as
every `terminal` call does. The only way to stop this is an Allow rule the user writes by hand
in `~/.apogee/config.yaml` (`allow: terminal: [git fetch, git pull]`), and a new user doesn't
know that.

Seen 2026-12-12: `git fetch -q origin` was escalated with `unconfined: true` and prompted the user. In confined Auto a fetch often works
inside the box (the network, unix sockets and the keychain are open; writes under the
workspace's `.git` are allowed), but a credential helper that has to write, or a sibling
repository outside the workspace, needs the escalation (`sandbox-git-auth-hangs`,
`credentialed-cli-confined-fails`, ADR 0113).

Owner direction (2026-12-12): allow `git fetch` and `git pull` by default. `git push` stays
asking, since what it sends cannot be recalled.

Design questions to settle, probably in an ADR that amends ADR 0113 and ADR 0096. Today every
rule is the user's own (global, written by hand) or an adopted project rule; no built-in rule
exists.
- **Unattended runs.** An Allow rule also answers the escalation in `apogee headless` and
  `apogee daemon` (ADR 0113). Should a built-in default apply there too, or only where a human
  is present?
- **Prefix breadth.** A `terminal` rule is a word prefix, so `git fetch` also matches
  `git fetch https://other-host/…` and `git pull` matches `git pull --rebase <url> <branch>`.
  Should the default cover only the bare forms (no URL argument, a configured remote only)?
- **`git pull` writes the working tree and runs a merge.** Unconfined, a merge can run a
  repo-configured hook (`core.hooksPath`), a filter or a textconv driver. The escalation trust
  guard (ADR 0113 decision 8, `adr-0113-amend-1210`) refuses transport-trust keys; check that
  it, or `git-remote-program-keys`, also covers the keys a merge executes, before `git pull`
  runs unattended by default. If not, start with `git fetch` alone.
- **Visibility and opt-out.** The user must be able to see the default (transcript line,
  `/settings` Allow rules section) and switch it off.
- **Docs.** `docs/manual/configuration.md` §Commands that run without asking and the `Allow rule`
  glossary Note describe only user-written and adopted project rules ("a global one … is only written by hand"). Both change.

Related: `needless-network-escalation` (fewer needless escalations from the model's side).

## Acceptance

- With no `allow:` block in any config, an escalated `git fetch` (and `git pull`, unless the design limits the default to fetch) in confined Auto runs without a prompt, and the transcript says a built-in default allowed it
- `git push` and every other escalated command still prompt
- The user can see the default in `/settings` and switch it off; the decision on headless/daemon runs and on prefix breadth is recorded in an ADR
- `docs/manual/configuration.md` and the `Allow rule` glossary Note describe the built-in default
