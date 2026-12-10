---
title: ADR 0113 context
---

A credentialed CLI cannot finish inside Auto's workspace confinement: it must write a token cache or
a lock file outside the workspace. Reads, network, unix sockets and the macOS keychain are open; only
the write fails. Seen on macOS (issue `credentialed-cli-confined-fails`):

- `git push` over HTTPS with Git Credential Manager (issue `sandbox-git-auth-hangs`). The
  2026-12-03 override (`adr-0056-amend-1203`) skips Git Credential Manager in a confined call, so the
  push fails fast, but it still cannot log in; an inherited askpass program (VS Code's) waits or is
  denied on its bare `mktemp`.
- `pac env fetch` (Power Platform CLI): the MSAL lock file under
  `~/Library/Application Support/Microsoft/PowerAppsCli/` is denied after a silent retry of about
  60 s. `az` (`~/.azure/`) behaves the same way.

Ask-before and Allow-edits do not hit this: an approved `terminal` call there already runs
unconfined (`resolveLadder`, ADR 0012 decision 5). In Auto the only loosens are blanket —
`/confine off`, `unconfined-hosts`, `confine-to-workspace: false` — and the owner does not want to
drop the box for a whole session to push one commit. A first answer, a host-side `git_sync` tool,
was planned and held the same day: it covered git only, and every other credentialed CLI would need
its own tool.

The shipped precedent for "approval runs this one call unconfined" is the runtime demote
`confineFallback` (contract §4): a forced gate after a confinement failure. It cannot be reused as
is: a forced gate skips Allow rules (ADR 0096 decision 3), so headless and daemon runs could never
pass it, and it fires only after a failed run.

Prior art (2026-12-10): Codex CLI's shell argument `sandbox_permissions: require_escalated` with a
`justification`; Claude Code's `dangerouslyDisableSandbox` retry and `excludedCommands`; Gemini
CLI's offer of a one-time expansion after it parses a denial.
