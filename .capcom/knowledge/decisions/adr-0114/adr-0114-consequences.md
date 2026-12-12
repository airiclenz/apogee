---
title: ADR 0114 consequences
---

- **A sibling repository is reachable by an approved call.** An escalated `git commit` or `git push`
  with `workdir` set to a repository beside the workspace now runs through the trust guard and, on a
  yes, runs there. So does any approved or unfenced call: the `workdir` names where the user's own
  approval already lets a `cd` go.
- **No pointless prompt.** A confined call with an out-of-root `workdir` is refused before the pane,
  so the user is never asked a question whose answer changes nothing.
- **The resolution takes the fence as an input.** The tools' `workdir` resolution and the trust
  guard's must agree on where a call runs, so both take whether the call runs confined as an input;
  the guard, the gate-side refusal and the tools' `Execute` read one rule.
- **Allow rules ask more, never less.** A rule-covered line with an out-of-root `workdir` now asks
  where before it was refused after the fact; a rule still never answers it.
- **Docs follow.** The manual's escalation and Allow-rule sections and the `workdir` descriptions in
  the exec tools' schemas state the rule.
