---
title: A credentialed CLI cannot log in under Auto's workspace confinement, and no single call can be approved outside it
status: done
type: feature
priority: 2
plan: 2026-12-10 - 01 - confined-call-escalation-plan
created: 2026-12-10T09:21:49Z
closed: 2026-12-10T11:50:34Z
reason: "Resolved by plan 2026-12-10 - 01 - confined-call-escalation-plan (archived at eddf21b48): terminal unconfined+justification escalation in confined Auto, ordinary gate, covering Allow rule answers headless, repo-local transport-trust guard, labels name escalation. Known gap: the trust guard reads only the model's command line (sh -c wrappers, accepted by ADR 0113 decision 8; a GIT_DIR in the operator's own env is not examined)."
---

In Auto with `confine-to-workspace: true`, a credentialed CLI cannot finish inside workspace
confinement, because it must write a token cache or lock file outside the workspace. Reads,
network, unix sockets and the macOS keychain (mach-lookup) are open; only the write fails.
Ask-before and Allow-edits do not hit this: an approved `terminal` call there runs unconfined
(`resolveLadder`, ADR 0012 D5). In Auto there is no way to approve one call outside the box;
the only loosens are blanket (`/confine off`, `unconfined-hosts`, `confine-to-workspace: false`).

Seen so far (macOS):
- `git push` over HTTPS with Git Credential Manager: see [sandbox-git-auth-hangs](.capcom/issues/sandbox-git-auth-hangs.md).
- `pac env fetch` (Power Platform CLI 2.16.1), session `20261210T084123Z-1500e5da`: MSAL lock file
  `~/Library/Application Support/Microsoft/PowerAppsCli/tokencache_msalv3_keychain.dat.lockfile`
  denied; pac wraps it as "ExternalTokenManagement Authentication Requested but not configured
  correctly". MSAL retries the lock silently for about 60 s first, so apogee's denial watch
  could not stop it early (65 s call). pac also needs to rewrite `authprofiles_v2.json` on a
  token refresh. `az` (`~/.azure/`) will behave the same way.
- macOS fact: bare `mktemp` and `mktemp -t` ignore `TMPDIR` and always use the per-user
  `/var/folders/<x>/T` dir, so seeding `TMPDIR` into scratch does not cover shell scripts.

Prior art (researched 2026-12-10):
- Codex CLI: shell arg `sandbox_permissions` = `require_escalated` + `justification` (whole
  command unconfined, user approves, optional saved prefix rule) or `with_additional_permissions`
  (named extra paths/network for one call). Writable set includes `$TMPDIR` and `/tmp`.
- Claude Code: `dangerouslyDisableSandbox` retry with a permission prompt; `excludedCommands`
  patterns (e.g. `git push *`) run outside the sandbox through the normal permission flow;
  warns never to make `~/.azure`/`~/.config/gcloud` writable (code planted there runs later
  outside the sandbox).
- Gemini CLI: parses denials from a failed command and offers a one-time "sandbox expansion".
- Credential proxies (Claude Code `injectHosts`, NVIDIA OpenShell) do not help MSAL tools.

## Why

"Simple tasks" (push, pull, a pac or az query, a deploy) are a normal part of agent work. Today
the only answer in Auto is to switch confinement off for the whole session, which the owner
does not want. Each failure also costs a slow, silent wait.

Owner direction (2026-12-10): one general mechanism, not one tool per CLI —
1. In Auto, the model may ask to run ONE `terminal` call outside confinement, and the user
   approves it (the same way Ask-before already runs an approved call unconfined).
2. Existing allow rules (ADR 0096; e.g. `allow: git push`, `allow: pac env`) can pre-answer
   that request, so headless and daemon runs work too.
This supersedes `adr-0012-amend-0721` (c) and (d) (no loosen through the approval popup; only a
user act loosens) and needs a new ADR. It replaces the held git-only plan
`2026-12-10 - 00 - confined-git-sync-tool-plan`.

## Acceptance

- A new ADR records the per-call escalation and its allow-rule pre-approval, and amends ADR 0012.
- In Auto with confinement on, the model can request one unconfined `terminal` call; the
  Approver is asked, and an approved call runs unconfined; a refused one does not run.
- An allow rule covering the command answers the request without a prompt, also in a headless run.
- A git network call run this way refuses repo-local transport-trust settings (proxy, sslVerify
  off, extraHeader, url insteadOf), as designed in the held plan's Trust guard.
- A confined call that fails on a credential write tells the model it can request escalation.

## Log

- 2026-12-10 Airic Lenz: Owner calls 2026-12-10 (AskUserQuestion), recorded as ADR 0113: terminal args unconfined+justification (not an offer after denial); a yes runs fully unconfined (no named extra paths); any covering Allow rule answers, global or adopted project; session yes keyed by the exact call (justification out of the key); args in the schema only in Auto with confinement on, every model and Bypass too; macOS per-user temp dir is a separate issue; no pac-specific fast-fail; the held git_sync plan is archived with a note.
