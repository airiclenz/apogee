---
title: ADR 0114 rejected
---

- **Keep `workdir` fenced everywhere and improve the refusal.** The refusal could say why and name a
  `cd` in the command. But then the trust guard's remedy (set `workdir`, do not move inside the
  command) and the fenced `workdir` contradict each other for every escalated git line in a sibling
  repository, and the fence still guards nothing a `cd` cannot undo on an unfenced call.
- **Let a rule-answered call's `workdir` leave the workspace too.** A rule is matched against the
  command line, not the directory it runs in; letting it answer an out-of-root `workdir` would let a
  rule written for this workspace run in any repository, and would contradict
  `adr-0096-amend-1010`'s bound on a rule-answered line's `cd`.
- **Widen the box with the `workdir`.** A confined call whose `workdir` lies outside could have that
  directory added as a writable root. ADR 0113 decision 4 already rejects widening the box with
  named paths; a call that must run outside goes through escalation and a user act.
