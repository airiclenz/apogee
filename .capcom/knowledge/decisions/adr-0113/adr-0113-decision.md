---
title: ADR 0113 decision
---

1. **The model asks; one call, by argument.** The `terminal` tool gains two arguments:
   `unconfined` (boolean) and `justification` (string, the model's reason, asked for whenever
   `unconfined` is true). They change one call only. Dispatch reads them into the resolution input,
   the way it reads a write target, and the pure `resolve` decides — never the Driver (ADR 0031:
   the TUI, headless, the daemon and the bench get one answer). Recipe stages build their own
   `terminal` arguments and never carry the flag.

2. **Where it applies.** Only in Auto, with confinement effectively on and a backend that fences
   the filesystem — the one cell where a `terminal` call would otherwise run confined. There an
   escalated call resolves to an **ordinary Approval gate** (the verdict Auto already gives a call
   it cannot confine) whose reason says the model asks to run this command outside workspace
   confinement. Elsewhere the flag changes nothing: Plan still refuses; Ask-before and
   Allow-edits already gate and run an approved call unconfined; Auto with confinement off already
   runs unconfined; Auto on a backend that cannot fence already gates.

3. **The schema shows the arguments only where they work.** The two arguments are in the
   `terminal` schema only when decision 2's cell holds for the session, for every model and in
   Bypass too: it is a capability of the tool, not a model-shaping Reaction, and without it confined
   Auto cannot finish a push or a CLI login at all. Elsewhere the schema is unchanged. A call that
   sends the flag where it is not offered (a schema sent before a `/mode` or `/confine` switch) is
   resolved as that cell resolves any call.

   > **Amended 2026-12-12 (`needless-network-escalation`).** In the cell, the `unconfined`
   > description varies only by the box's network policy. A box whose policy leaves the network
   > open (an empty `ConfinementBox.NetworkAllow`, the default — ADR 0012) says so: the network is
   > open inside the box, so a download or web request (curl, wget) runs without escalating; it
   > names no package fetch, which can still fail confined. A box whose policy denies network keeps
   > the wording this decision shipped with, byte-identical, and outside the cell the plain schema
   > is unchanged. The new wording ships on for every model, Bypass included, before bench
   > evidence: by the owner's ratified bench gate (plan `2026-12-12 - 01 -
   > builtin-git-fetch-and-network-wording-plan`) it supersedes, for this text alone, the ship-off
   > rule of AGENTS.md's hard invariant and `docs/manual/configuration.md` §"The ship-off keys";
   > an apogee-sim bench arm measures it, and `needless-network-escalation` stays open until it
   > reports.

4. **A yes runs the call fully unconfined.** No box at all — the same run an approved Ask-before
   call gets. The user approves the whole command line they see. The box is not widened with named
   paths.

5. **Who may say yes.** The Approver, or any Allow rule that covers the command line — global or
   adopted project rules alike (ADR 0096). A rule already means "this command may run, and
   unconfined" in Ask-before; it means the same here. With no Approver and no covering rule
   (headless, a Firing), the call is refused and does not run. The Approval pane offers "Always
   allow this session" for the exact call, keyed by the command, workdir and timeout — the
   justification is left out of the key — and the "Always in this project" rule row, as on any
   ordinary gate. Every rule-answered escalation is audited like every rule-answered call.

   > **Amended 2026-12-12 (ADR 0115).** "Any Allow rule that covers the command line" includes a
   > built-in one: apogee ships a `git fetch` rule (layer `built-in`), live while the global-only
   > `builtin-allow-rules` is true, that answers this gate under a stricter match than a user
   > rule's word prefix, steps aside when the repository's `local` or `worktree` config carries a
   > program or transport-trust key, and runs the line it answers with the git neutralisers. With
   > no Approver it is a yes, as a covering user rule is.

6. **Every guard above the gate still holds.** A Tier-1 refusal still refuses. A Tier-2 forced look
   or a Reaction's `ask` turns the gate into a forced gate: the user must look, no rule and no
   session yes answers it, and a yes runs the call unconfined. A Reaction's `deny` still denies.

7. **The model's reason is shown as the model's words.** The pane's reason line is apogee's own
   wording; the `justification` appears in the arguments block, untrusted text like every argument.
   A missing justification does not block the call; the pane shows the call without one.

8. **Trust guard for git network calls.** Before an escalated call whose command line runs a git
   network verb (`security.RunsGitNetworkVerb`), apogee reads the repository's config host-side and
   refuses the call — no gate, no run — with a note naming each key and scope, when a `local` or
   `worktree` entry (includes followed) sets a transport-trust key: `http[.<url>].proxy`,
   `http[.<url>].sslVerify` false, `http[.<url>].sslCAInfo`/`sslCAPath`/`sslCert`/`sslKey`,
   `http[.<url>].extraHeader`, `http[.<url>].curloptResolve`, `http[.<url>].cookieFile`,
   `url.<base>.insteadOf`/`pushInsteadOf`. Global and system settings still apply. Why: an
   unconfined git uses the user's login, and a committed repo-local setting could send that login
   to another host — possibly with no human watching when a rule answers. The guard reads the
   repository at the call's `workdir` only, so an escalated line that runs a git network verb
   after moving elsewhere — a `cd`, `git -C`, `--git-dir`, `--work-tree` or a `GIT_DIR=`
   assignment — is refused with a note to set `workdir` instead. A config read that fails or
   outlasts its backstop refuses too, with a note saying why (fail closed). The guard reads the
   model's command line only; a script that runs git inside is what the user approved.

   > **Amended 2026-12-12 (ADR 0114).** "The repository at the call's `workdir`" includes a
   > `workdir` outside the workspace: an escalated call runs unconfined, so its `workdir` follows
   > ADR 0114 decision 1 and may name any directory, and the guard reads the repository there.
   > The inherited `GIT_DIR`, `GIT_WORK_TREE` and `GIT_COMMON_DIR` are read too
   > (`adr-0113-amend-1210b`).

9. **Confined calls fail fast and point at escalation.** Every confined spawn runs git with no
   askpass program (`GIT_ASKPASS` and `SSH_ASKPASS` set empty; git then skips `core.askPass` too),
   so a login nothing can answer in the box ends in seconds. When escalation is offered (decision
   3), the confinement-denial label and the git login label tell the model it can call `terminal`
   again with `unconfined: true` and a justification, and that the user is asked to approve.
   Where it is not offered, the labels keep telling the model to ask the user.

10. **Auto-loosening stays forbidden.** apogee never escalates on its own: no retry outside the
    box after a denial, no flag set by the engine. Escalation exists only as a model request that a
    user act — an answer in the pane, or a rule the user wrote or adopted — grants.

    > **Amended 2026-12-12 (ADR 0115).** A third grantor answers the model's request: a built-in
    > Allow rule, which apogee ships and the user switches off with the global
    > `builtin-allow-rules: false`. The only one covers a strict `git fetch` of a configured remote.
    > It answers a request the model made and never starts one, so the engine still never sets the
    > flag and never retries outside the box.
