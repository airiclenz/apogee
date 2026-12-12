---
title: ADR 0115 decision
---

1. **A third Allow rule layer: built-in.** apogee may ship Allow rules in its own code. A built-in
   rule is neither written by hand nor adopted, lives in no config file, and is the same in every
   project. Its layer is `built-in` (beside `global` and `project`). The engine applies it with the
   other rules, before anyone is asked, so every Driver — the TUI, `apogee headless`,
   `apogee daemon` — gets the same answer (ADR 0031). Each built-in rule is named in a decision
   record; this record names the first and only one.

2. **One built-in rule: `git fetch`.** `git pull` and `git push` keep asking, as does every other
   command.

3. **A stricter match than a word prefix.** The built-in rule covers a line only when all of these
   hold:
   - the line is one simple command, `git fetch`, with no git global options before the
     subcommand (no `-C`, `-c`, `--git-dir`, `--work-tree`, `--exec-path`, …);
   - every flag is on the allowlist: `-q`/`--quiet`, `-v`/`--verbose`, `--all`, `-p`/`--prune`,
     `-P`/`--prune-tags`, `-t`/`--tags`, `-n`/`--no-tags`;
   - a first positional argument, when there is one, names a remote configured in the repository;
   - every later positional is a refspec that does not start with `-`.

   A URL, a path, `--upload-pack`, any other flag, a wrapper (`sudo`, `env`, `timeout`, …), a
   `NAME=value` prefix, a redirect, a substitution, a leading `cd` (even one into the workspace, which `adr-0096-amend-1010`
   still lets a user rule match) or a second command means the rule
   does not cover the line, and the call asks. The bounds every rule carries still hold: a non-empty
   `workdir` outside the workspace asks (ADR 0114 decision 5), and no rule applies on Windows `cmd`.

4. **It steps aside on a risky repository config.** The built-in rule does not cover a line when the
   repository's `local` or `worktree` git config carries a key matching
   `gitconfigkeys.WriteViewSource` (a key that makes git run a program) or
   `gitconfigkeys.IsTransportTrustKey` (a key that moves its transport trust). The call then asks,
   in every mode; on an escalated line the trust guard still refuses a transport-trust key first
   (ADR 0113 decision 8, `adr-0113-amend-1210`). A config read that fails means the rule does not
   cover.

5. **A line it answers runs hardened.** A `terminal` line the built-in rule answers runs with the
   git neutralisers (`gitconfigkeys.Neutralisers`, the settings apogee's own git calls carry) in
   its environment, so a key the step-aside read missed still cannot reach a program.

6. **Where it answers.** Every gate a user-written `git fetch` rule would answer, in any mode: the
   ordinary gate of Ask-before and Allow-edits, Auto's gate for a call it cannot confine, and Auto's
   escalation gate (`adr-0096-amend-1210`). Never a refusal (Plan, Tier 1), never a forced look
   (Tier 2), and a Reaction's `ask` or `deny` still wins (ADR 0096 decision 3, ADR 0113 decision
   6). With no Approver (headless, a Firing) it is a yes, as a covering user rule is.

7. **Visible and audited.** A call it answers emits the audit event every rule-answered call emits
   and the transcript line ``approval allowed by built-in rule `git fetch`: terminal``. The
   `/settings` Allow rules section lists the rule with layer `built-in` while it is live; it cannot
   be removed, adopted or rejected there.

8. **One switch: `builtin-allow-rules`.** A bool, default `true`, global-only: a project config can
   neither set nor unset it (ignored with a notice, ADR 0096 decision 6). `false` switches every
   built-in rule off, in every Driver; the `/settings` row for the rule is then absent and the off
   state shows on the key's own row. A user rule is untouched by the key.

9. **The engine still never loosens on its own.** A built-in rule only answers a call the model
   made, as a user rule does; apogee never sets `unconfined` and never retries outside the box
   (ADR 0113 decision 10). What it grants is named here, shown in `/settings` and withdrawn by one
   global key.
