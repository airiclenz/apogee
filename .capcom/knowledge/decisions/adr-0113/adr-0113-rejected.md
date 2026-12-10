---
title: ADR 0113 rejected
---

- **An offer after a denial (Gemini style).** The call first runs confined and must fail before the
  offer: pac waits about 60 s before it fails, and the offer depends on reading the denial right.
  The argument lets the model ask before the slow failure, and a rule can answer it.
- **Expanded box: named extra writable paths for one call (Codex `with_additional_permissions`).**
  The model must know which paths a CLI writes, and a writable tool config dir (`~/.azure`,
  `~/.config/gcloud`) lets code planted there run later outside every box.
- **Reuse the forced demote gate (`confineFallback`).** A forced gate skips Allow rules, so a
  headless run could never pass it, and it needs a failed run first.
- **Only global rules answer an escalation.** It gives one rule two meanings by layer; an adopted
  project rule is already pinned to its content by Adoption.
- **A separate rule list for escalation (`allow-unconfined:`).** More config surface for the same
  meaning a rule already has in Ask-before.
- **No session yes; ask each time.** It needs a new "rule-answerable but never cached" gate kind,
  and the session yes is keyed to the exact call.
- **A host-side `git_sync` tool** (the held plan). Git only; every other credentialed CLI would need
  its own tool.
- **A credential broker inside `terminal`**, or a credential proxy. The model could read a token
  the broker hands the child, and MSAL tools do not go through a proxy.
- **Ship the arguments off until bench evidence.** Confined Auto cannot push or log in at all
  without them; there is no bare-loop behaviour for them to regress.
