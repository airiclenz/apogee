---
title: ADR 0115 rejected
---

- **Built-in rules for `git fetch` and `git pull`.** The owner's first direction. A pull runs a
  merge in the working tree, and a merge can run a repo-configured hook, filter, textconv or merge
  driver; the trust guard checks transport keys only, and the neutralisers do not cover every
  program a merge can reach. An unattended pull by default would run them unconfined with no human
  watching. `git fetch` writes only refs and objects under `.git`; pull stays a user's rule to write.
- **Answer only where a human is present.** A built-in rule that answered in the TUI alone would
  keep an unattended run (`apogee headless`, a Firing) failing a fetch it needs, and would make the
  engine's answer depend on the Driver, against ADR 0031 and ADR 0096 decision 3. The stricter
  match, the step-aside and the hardened environment are what make an unattended yes safe.
- **A plain word-prefix match, as a user rule has.** `git fetch` as a prefix also matches
  `git fetch --upload-pack=<cmd>`, which runs a program, and `git fetch <url>`, which sends the
  user's login to a host the repository never named. A rule shipped on by default must cover only
  the forms that fetch from a configured remote.
- **Ship it as a line in the user's `~/.apogee/config.yaml`.** A written default would be a global
  user rule with a word-prefix match, so it would inherit that match's breadth; it would reach only
  users whose config apogee wrote, and a user who edits it could not tell a shipped line from their
  own.
