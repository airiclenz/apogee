---
title: ADR 0115 context
---

`git fetch` is routine in a coding agent, yet apogee asked for approval every time one needed to run
outside Auto's confinement, and in Ask-before and Allow-edits on every call, as any `terminal` call
does (issue `git-sync-always-prompts`). In confined Auto a fetch often works inside the box, but a
credential helper that has to write, or a login only the unconfined user has, needs an escalation
(ADR 0113), and each escalation is a prompt.

The only way to stop the prompt was an Allow rule (ADR 0096) the user writes by hand in
`~/.apogee/config.yaml` (`allow: terminal: [git fetch]`), and a new user does not know that. Every
rule was the user's own: a global rule written by hand, or a project rule the user adopted. No rule
apogee itself supplied existed, and the records said so: ADR 0096 decision 3 ("only the user's own
answers build it"), ADR 0113 decision 10 and `adr-0012-amend-1210` ("a rule the user wrote or
adopted", "only a user act grants").

A plain `git fetch` word-prefix rule is too broad to ship on by default:

- `git fetch https://other-host/…` and `git fetch <path>` fetch from somewhere the repository never
  named, with the user's login when the call runs unconfined.
- `git fetch --upload-pack=<cmd>` runs a program the model chose.
- A repository's committed `local` config can name a program git runs on a fetch, or move its
  transport trust (`http.<url>.proxy`, `url.<base>.insteadOf`, …), and a rule answers with no human
  watching. The Escalation trust guard (ADR 0113 decision 8) refuses the transport-trust keys on an
  escalated line; an ordinary Ask-before gate has no such guard.

The owner directed (2026-12-12) that a routine sync should not prompt, that `git push` keep asking
since what it sends cannot be recalled, and that the default be visible and switchable off.
`git pull` was in the first direction; a pull runs a merge, which can run repo-configured hooks,
filters and drivers that neither the trust guard nor the neutralisers fully cover, so it is left
out (see `adr-0115-rejected`).
