---
title: ADR 0115 consequences
---

- **A routine fetch runs without a prompt.** With no `allow:` block anywhere, an escalated
  `git fetch -q origin` in confined Auto, and the same line at Ask-before's gate, runs and the
  transcript names the built-in rule. `git pull`, `git push` and a fetch outside the match still ask.
- **An unattended run can fetch.** In `apogee headless` and a Firing the built-in rule is the yes an
  escalated fetch gets when no user rule covers it.
- **A new layer value.** `domain.AllowRuleLayer` gains `built-in`; the transcript line, the audit
  event and the `/settings` Allow rules section show it.
- **A new global-only config key.** `builtin-allow-rules` joins the key registry as global-only,
  with a `/settings` row.
- **A risky repository asks.** A repository whose `local` config names a program git runs, or moves
  its transport trust, gets no built-in yes; a human sees the call.
- **The rule records are refined.** ADR 0113 decisions 5 and 10, ADR 0096 decisions 2 and 3 and its
  amendment of 2026-12-10, and ADR 0012's amendments of 2026-07-21 (d) and 2026-12-10 carry dated
  blockquotes naming the built-in layer.
- **Docs follow.** The manual's Allow-rule section and the `Allow rule` glossary Note describe the
  built-in rule and its key.
